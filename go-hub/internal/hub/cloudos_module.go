package hub

import (
	"archive/zip"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gofrs/flock"
)

const (
	cloudOSAsset = "cloudos-ui.zip"
	// Security ceilings for a static desktop, independent of Hub output budgets.
	cloudOSZIPLimit             = 8 << 20
	cloudOSExpandedLimit        = 32 << 20
	cloudOSFileLimit            = 2048
	cloudOSHeaderLimit          = 1024
	cloudOSReleaseMetadataLimit = 256 << 10
	cloudOSReleaseTimeout       = 30 * time.Second
)

var cloudOSTag = regexp.MustCompile(`^v?[0-9][A-Za-z0-9._+-]{0,62}$`)

type cloudOSRelease struct {
	Version string `json:"version"`
	Digest  string `json:"digest"`
	Size    int64  `json:"size"`
}

func validCloudOSRelease(r cloudOSRelease) bool {
	digest, hasPrefix := strings.CutPrefix(r.Digest, "sha256:")
	decoded, err := hex.DecodeString(digest)
	return cloudOSTag.MatchString(r.Version) && hasPrefix && err == nil && len(decoded) == sha256.Size &&
		digest == strings.ToLower(digest) && r.Size > 0 && r.Size <= cloudOSZIPLimit
}

type cloudOSSource struct{ api, download string }

func cloudOSReleaseSource(mirror string) (cloudOSSource, error) {
	api, download := "https://api.github.com", "https://github.com"
	if mirror != "" {
		u, err := url.Parse(mirror)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
			(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
			return cloudOSSource{}, errors.New("Cloud OS release mirror must be an HTTPS origin")
		}
		api, download = "https://"+u.Host, "https://"+u.Host
	}
	return cloudOSSource{api + "/repos/megamen32/cloudos/releases/latest", download + "/megamen32/cloudos/releases/download/"}, nil
}

func checkCloudOSRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 || req.URL.Scheme != "https" || req.URL.User != nil {
		return errors.New("untrusted Cloud OS release redirect")
	}
	host := via[0].URL.Host
	if req.URL.Host == host || host == "github.com" &&
		(req.URL.Host == "release-assets.githubusercontent.com" || req.URL.Host == "objects.githubusercontent.com") {
		return nil
	}
	return errors.New("untrusted Cloud OS release redirect")
}

func openCloudOSDownload(ctx context.Context, client *http.Client, address string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, errors.New("Cloud OS release or asset is unavailable")
	}
	return res.Body, nil
}

func decodeCloudOSRelease(data []byte) (cloudOSRelease, error) {
	var metadata struct {
		Tag        string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
		Assets     []struct {
			Name   string `json:"name"`
			Size   int64  `json:"size"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	if len(data) > cloudOSReleaseMetadataLimit || json.Unmarshal(data, &metadata) != nil ||
		metadata.Draft || metadata.Prerelease {
		return cloudOSRelease{}, errors.New("invalid Cloud OS release metadata")
	}
	var release cloudOSRelease
	for _, asset := range metadata.Assets {
		if asset.Name == cloudOSAsset {
			if release.Version != "" {
				return cloudOSRelease{}, errors.New("duplicate Cloud OS release asset")
			}
			release = cloudOSRelease{metadata.Tag, asset.Digest, asset.Size}
		}
	}
	if !validCloudOSRelease(release) {
		return cloudOSRelease{}, errors.New("Cloud OS release is missing a valid ZIP asset or SHA-256 digest")
	}
	return release, nil
}

func latestCloudOSRelease(ctx context.Context, client *http.Client, source cloudOSSource) (cloudOSRelease, error) {
	body, err := openCloudOSDownload(ctx, client, source.api)
	if err != nil {
		return cloudOSRelease{}, err
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, cloudOSReleaseMetadataLimit+1))
	if err != nil {
		return cloudOSRelease{}, err
	}
	return decodeCloudOSRelease(data)
}

func cloudOSPath(configDir string) string {
	if configDir == "" {
		return ""
	}
	return filepath.Join(configDir, "modules", "cloudos.bundle")
}

func parseCloudOSHeader(header []byte, size int64) (cloudOSRelease, error) {
	var release cloudOSRelease
	if err := json.Unmarshal(header, &release); err != nil || !validCloudOSRelease(release) ||
		size != int64(len(header))+release.Size {
		return cloudOSRelease{}, errors.New("invalid installed Cloud OS bundle")
	}
	return release, nil
}

func readCloudOSHeader(file *os.File) (cloudOSRelease, int64, error) {
	info, err := file.Stat()
	if err != nil {
		return cloudOSRelease{}, 0, err
	}
	header, err := bufio.NewReaderSize(file, cloudOSHeaderLimit).ReadSlice('\n')
	if err != nil {
		return cloudOSRelease{}, 0, err
	}
	release, err := parseCloudOSHeader(header, info.Size())
	return release, int64(len(header)), err
}

func installedCloudOS(filename string) (cloudOSRelease, error) {
	file, err := os.Open(filename)
	if errors.Is(err, os.ErrNotExist) {
		return cloudOSRelease{}, nil
	}
	if err != nil {
		return cloudOSRelease{}, err
	}
	defer file.Close()
	release, _, err := readCloudOSHeader(file)
	return release, err
}

// Validate every entry before publication. Files stay in the verified ZIP;
// there is no extraction (and no archive-controlled path on the host).
func validateCloudOSZIP(z *zip.Reader) error {
	if len(z.File) > cloudOSFileLimit {
		return errors.New("too many Cloud OS ZIP entries")
	}
	seen := make(map[string]bool, len(z.File))
	var expanded uint64
	for _, entry := range z.File {
		name := strings.TrimSuffix(entry.Name, "/")
		mode := entry.Mode()
		if name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00") || seen[name] ||
			(!mode.IsRegular() && !mode.IsDir()) || entry.UncompressedSize64 > cloudOSExpandedLimit-expanded {
			return errors.New("invalid Cloud OS ZIP entry")
		}
		seen[name] = true
		expanded += entry.UncompressedSize64
		if mode.IsDir() {
			if !strings.HasSuffix(entry.Name, "/") || entry.UncompressedSize64 != 0 {
				return errors.New("invalid Cloud OS ZIP directory")
			}
			continue
		}
		reader, err := entry.Open()
		if err != nil {
			return err
		}
		n, readErr := io.Copy(io.Discard, io.LimitReader(reader, int64(entry.UncompressedSize64)+1))
		reader.Close()
		if readErr != nil || n != int64(entry.UncompressedSize64) {
			return errors.New("damaged Cloud OS ZIP entry")
		}
	}
	index, err := fs.Stat(z, "index.html")
	if err != nil || !index.Mode().IsRegular() || index.Size() == 0 {
		return errors.New("Cloud OS ZIP must contain a nonempty index.html at its root")
	}
	return nil
}

func publishCloudOS(ctx context.Context, client *http.Client, source cloudOSSource, filename string, release cloudOSRelease) error {
	body, err := openCloudOSDownload(ctx, client, source.download+url.PathEscape(release.Version)+"/"+cloudOSAsset)
	if err != nil {
		return err
	}
	defer body.Close()
	stage, err := os.CreateTemp(filepath.Dir(filename), "cloudos-*.stage")
	if err != nil {
		return err
	}
	defer os.Remove(stage.Name())
	defer stage.Close()
	header, err := json.Marshal(release)
	if err != nil {
		return err
	}
	header = append(header, '\n')
	if _, err := stage.Write(header); err != nil {
		return err
	}
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(stage, hash), io.LimitReader(body, release.Size+1))
	if err != nil || n != release.Size || "sha256:"+hex.EncodeToString(hash.Sum(nil)) != release.Digest {
		return errors.New("Cloud OS ZIP SHA-256 or size does not match the release")
	}
	z, err := zip.NewReader(io.NewSectionReader(stage, int64(len(header)), n), n)
	if err != nil {
		return err
	}
	if err := validateCloudOSZIP(z); err != nil {
		return err
	}
	if err := stage.Sync(); err != nil {
		return err
	}
	if err := stage.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(stage.Name(), filename)
}

func replyCloudOSStatus(w http.ResponseWriter, release cloudOSRelease) {
	writeJSON(w, http.StatusOK, struct {
		Installed bool   `json:"installed"`
		Version   string `json:"version,omitempty"`
	}{release.Version != "", release.Version})
}

func cloudOSModuleError(w http.ResponseWriter, status int, detail string) {
	writeJSON(w, status, map[string]string{"detail": detail})
}

func (s *Server) adminCloudOSModule(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.authenticatedAdminCookie(r) {
		cloudOSModuleError(w, http.StatusUnauthorized, "Войдите в панель как администратор")
		return
	}
	// This local password session is independent of the shared OAuth generation.
	releaseAuthAdmission(r)
	filename := cloudOSPath(s.cfg.ConfigDir)
	if filename == "" {
		cloudOSModuleError(w, http.StatusServiceUnavailable, "Хранилище модулей не настроено")
		return
	}
	if r.Method == http.MethodGet && r.URL.RawQuery == "" {
		release, err := installedCloudOS(filename)
		if err != nil {
			cloudOSModuleError(w, http.StatusInternalServerError, "Не удалось прочитать установленный модуль Cloud OS")
			return
		}
		replyCloudOSStatus(w, release)
		return
	}
	latest := r.Method == http.MethodGet && r.URL.RawQuery == "release=latest"
	switch {
	case latest:
	case r.Method == http.MethodPut || r.Method == http.MethodDelete:
		if !sameOriginAdminMutation(r, adminRequestOrigin(r)) {
			cloudOSModuleError(w, http.StatusForbidden, "Откройте панель с адреса этого узла")
			return
		}
	default:
		w.Header().Set("Allow", "GET, PUT, DELETE")
		cloudOSModuleError(w, http.StatusMethodNotAllowed, "Недопустимый запрос к модулю Cloud OS")
		return
	}
	var requested cloudOSRelease
	if r.Method == http.MethodPut {
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, cloudOSHeaderLimit))
		if err != nil || json.Unmarshal(data, &requested) != nil || !validCloudOSRelease(requested) {
			cloudOSModuleError(w, http.StatusBadRequest, "Не указана проверяемая версия Cloud OS")
			return
		}
	}
	if !latest {
		lock := flock.New(filepath.Join(s.cfg.ConfigDir, ".cloudos-module.lock"))
		held, err := lock.TryLock()
		if err != nil {
			cloudOSModuleError(w, http.StatusInternalServerError, "Хранилище модулей недоступно")
			return
		}
		if !held {
			cloudOSModuleError(w, http.StatusConflict, "Подождите: модуль Cloud OS уже меняется")
			return
		}
		defer lock.Close()
		if err := clearCloudOSStages(filename); err != nil {
			cloudOSModuleError(w, http.StatusInternalServerError, "Не удалось очистить временные файлы Cloud OS")
			return
		}
		if r.Method == http.MethodDelete {
			if err := os.Remove(filename); err != nil && !errors.Is(err, os.ErrNotExist) {
				cloudOSModuleError(w, http.StatusInternalServerError, "Не удалось удалить модуль Cloud OS")
				return
			}
			replyCloudOSStatus(w, cloudOSRelease{})
			return
		}
		if current, err := installedCloudOS(filename); err == nil && current == requested {
			replyCloudOSStatus(w, current)
			return
		}
	}
	source, err := cloudOSReleaseSource(s.cfg.CloudOSReleaseMirror)
	if err != nil {
		cloudOSModuleError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), cloudOSReleaseTimeout)
	defer cancel()
	client := &http.Client{CheckRedirect: checkCloudOSRedirect}
	release, err := latestCloudOSRelease(ctx, client, source)
	if err != nil {
		log.Printf("Cloud OS release: %v", err)
		cloudOSModuleError(w, http.StatusBadGateway, "Нет доступного проверяемого выпуска Cloud OS")
		return
	}
	if latest {
		writeJSON(w, http.StatusOK, release)
		return
	}
	if release != requested {
		cloudOSModuleError(w, http.StatusConflict, "Выпуск Cloud OS изменился; повторите установку")
		return
	}
	if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
		cloudOSModuleError(w, http.StatusInternalServerError, "Хранилище модулей недоступно")
		return
	}
	if err := publishCloudOS(ctx, client, source, filename, release); err != nil {
		log.Printf("Cloud OS install: %v", err)
		cloudOSModuleError(w, http.StatusBadGateway, "Не удалось установить и проверить пакет Cloud OS; прежняя версия не заменена")
		return
	}
	replyCloudOSStatus(w, release)
}

func clearCloudOSStages(filename string) error {
	dir := filepath.Dir(filename)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "cloudos-") && strings.HasSuffix(entry.Name(), ".stage") {
			if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// The signed admin session still gates the desktop and its assets. Nothing is
// fetched or opened until a browser requests Cloud OS or its module controls.
func (s *Server) cloudOSUI(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/cloudos" {
		http.Redirect(w, r, "/cloudos/", http.StatusTemporaryRedirect)
		return
	}
	if s.cfg.AdminPassword != "" && !s.adminSessionValid(r) {
		http.Redirect(w, r, "/admin/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
		return
	}
	releaseAuthAdmission(r)
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	file, err := os.Open(cloudOSPath(s.cfg.ConfigDir))
	if errors.Is(err, os.ErrNotExist) {
		cloudOSModuleError(w, http.StatusServiceUnavailable, "CloudOS UI is not installed")
		return
	}
	if err == nil {
		defer file.Close()
		err = serveCloudOSFile(w, r, file)
	}
	if err != nil {
		cloudOSModuleError(w, http.StatusServiceUnavailable, "Cloud OS module is unreadable; reinstall it from the admin panel")
	}
}

func serveCloudOSFile(w http.ResponseWriter, r *http.Request, file *os.File) error {
	release, offset, err := readCloudOSHeader(file)
	if err != nil {
		return err
	}
	z, err := zip.NewReader(io.NewSectionReader(file, offset, release.Size), release.Size)
	if err != nil {
		return err
	}
	name := strings.TrimPrefix(r.URL.Path, "/cloudos/")
	if name == "" {
		name = "index.html"
	}
	asset, err := z.Open(name)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrInvalid) {
		http.NotFound(w, r)
		return nil
	}
	if err != nil {
		return err
	}
	defer asset.Close()
	info, err := asset.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return nil
	}
	kind := mime.TypeByExtension(path.Ext(name))
	if kind == "" {
		kind = "application/octet-stream"
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	if r.Method == http.MethodGet {
		// Once streaming starts do not append an error document to the asset.
		if _, err := io.Copy(w, asset); err != nil {
			log.Printf("Cloud OS asset stream: %v", err)
		}
	}
	return nil
}
