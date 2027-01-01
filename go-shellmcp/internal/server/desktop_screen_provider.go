package server

import (
	"context"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/mcpclient"
	"github.com/megamen32/gptadmin/go-shellmcp/internal/supervisor"
)

const (
	screenStatusTool   = "desktop_status"
	screenDisplaysTool = "desktop_list_displays"
	screenCaptureTool  = "desktop_screenshot"
	screenClickTool    = "desktop_mouse_click"
)

func desktopProvider(ref string) bool { return ref == "agent-desktop" || ref == "nova" }

func screenMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func screenString(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func screenResultBody(result map[string]any) map[string]any {
	return screenMap(result["structuredContent"])
}

func unavailableScreen(state string) bool {
	switch state {
	case "locked", "screen_locked", "asleep", "display_asleep", "inactive", "unavailable", "login_window", "disconnected", "no_session", "no_console_session":
		return true
	}
	return false
}

func screenProblem(result map[string]any, input bool) string {
	failure := screenMap(screenResultBody(result)["error"])
	details := screenMap(failure["details"])
	if unavailableScreen(screenString(details, "session")) {
		return "asleep_or_locked"
	}
	if input && screenString(details, "cause") == "held_input_unrecorded" {
		return "input_permission"
	}
	switch screenString(failure, "code") {
	case "SESSION_LOCKED", "SESSION_UNAVAILABLE", "DISPLAY_ASLEEP", "SCREEN_LOCKED", "NO_DISPLAY", "NO_ACTIVE_SESSION":
		return "asleep_or_locked"
	case "SCREEN_RECORDING_DENIED", "SCREEN_CAPTURE_PERMISSION_DENIED":
		return "screen_permission"
	case "ACCESSIBILITY_DENIED", "INPUT_PERMISSION_DENIED", "POLICY_DENIED":
		return "input_permission"
	case "PERM_DENIED", "PERM_REQUIRED", "PERMISSION_DENIED", "PERMISSION_REQUIRED":
		if input {
			return "input_permission"
		}
		return "screen_permission"
	}
	return "slot_unavailable"
}

func screenStatusProblem(result map[string]any, input bool) string {
	body := screenResultBody(result)
	data := screenMap(body["data"])
	if body["ok"] != true {
		return screenProblem(result, input)
	}
	if unavailableScreen(screenString(screenMap(data["session"]), "state")) {
		return "asleep_or_locked"
	}
	// Tracing the provider could save screenshots outside the response.
	if data["tracing"] != false {
		return "slot_unavailable"
	}
	if data["platform"] == "macos" {
		permissions := screenMap(data["permissions"])
		if screenString(screenMap(permissions["screen_recording"]), "state") != "granted" {
			return "screen_permission"
		}
		if input && screenString(screenMap(permissions["accessibility"]), "state") != "granted" {
			return "input_permission"
		}
	}
	return ""
}

func screenNumber(m map[string]any, key string) float64 {
	v, ok := m[key].(float64)
	if !ok {
		return math.NaN()
	}
	return v
}

// The screenshot is always of display index 0, not a stitched virtual desktop.
func screenFirstDisplay(result map[string]any) (screenDisplay, bool) {
	body := screenResultBody(result)
	list, ok := body["data"].([]any)
	if body["ok"] != true || !ok || len(list) == 0 {
		return screenDisplay{}, false
	}
	row := screenMap(list[0])
	b := screenMap(row["bounds"])
	d := screenDisplay{screenString(row, "id"), screenNumber(b, "x"), screenNumber(b, "y"), screenNumber(b, "width"), screenNumber(b, "height")}
	return d, d.ID != "" && math.Abs(d.X) <= 1<<20 && math.Abs(d.Y) <= 1<<20 && d.Width > 0 && d.Height > 0 && d.Width <= 1<<16 && d.Height <= 1<<16
}

func screenImage(result map[string]any) (map[string]any, int, int) {
	if screenResultBody(result)["ok"] != true || result["isError"] == true {
		return nil, 0, 0
	}
	blocks, _ := result["content"].([]any)
	for _, item := range blocks {
		m := screenMap(item)
		data, mime := screenString(m, "data"), screenString(m, "mimeType")
		if m["type"] != "image" || len(data) == 0 || len(data) > screenMaxData || len(data)%4 != 0 || (mime != "image/png" && mime != "image/jpeg") {
			continue
		}
		if strings.ContainsAny(data, "\r\n") {
			continue
		}
		decoder := base64.NewDecoder(base64.StdEncoding.Strict(), strings.NewReader(data))
		cfg, format, err := image.DecodeConfig(decoder)
		if err != nil || "image/"+format != mime || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 16384 || cfg.Height > 16384 || cfg.Width*cfg.Height > 40_000_000 {
			continue
		}
		if _, err := io.Copy(io.Discard, decoder); err != nil {
			continue
		}
		return map[string]any{"mime": mime, "data": data, "width": cfg.Width, "height": cfg.Height}, cfg.Width, cfg.Height
	}
	return nil, 0, 0
}

func screenXY(frame screenFrameRef, x, y int) string {
	// On Retina, image pixels are not desktop points. Keep the first pixel at
	// the display origin and don't round the last one onto the next display.
	return fmt.Sprintf("%.6f,%.6f", frame.display.X+float64(x)*frame.display.Width/float64(frame.width),
		frame.display.Y+float64(y)*frame.display.Height/float64(frame.height))
}

func screenClickDelivered(result map[string]any) bool {
	body := screenResultBody(result)
	delivery := screenString(screenMap(screenMap(body["data"])["disposition"]), "delivery")
	return body["ok"] == true && result["isError"] != true && (delivery == "delivered_verified" || delivery == "delivered_unverified")
}

type screenBackend struct {
	s        *Server
	agent    supervisor.Agent
	epoch    uint64
	instance string
}

func (s *Server) screenBackend(ref string) (screenBackend, bool) {
	epoch := s.childMCP.Generation(ref)
	agent, err := s.supervisor.Agent(ref)
	// Only a local child can be known to drive this executor's own desktop.
	if err != nil || !desktopProvider(ref) || !agent.Enabled || agent.Transport != "stdio" {
		return screenBackend{}, false
	}
	return screenBackend{s, agent, epoch, strconv.FormatUint(epoch, 10)}, true
}

func (b screenBackend) call(ctx context.Context, tool string, args map[string]any) map[string]any {
	if !childToolAllowed(b.agent, tool) {
		return nil
	}
	ctx = mcpclient.WithExpectedGeneration(ctx, b.epoch)
	result, err := b.s.childMCP.CallTool(ctx, b.agent, tool, args)
	if err != nil {
		return nil
	}
	return result
}

func screenClickNotDelivered(result map[string]any) bool {
	errorBody := screenMap(screenResultBody(result)["error"])
	return screenString(screenMap(errorBody["disposition"]), "delivery") == "not_delivered"
}
