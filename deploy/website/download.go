package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const releaseBase = "https://github.com/" + repo + "/releases"
const winInstaller = "bezhands-setup.exe"
const macInstaller = "bezhands-macos.dmg"

var (
	stableTag = regexp.MustCompile(`^v[1-9][0-9]*$`)
	commitHex = regexp.MustCompile(`^[a-f0-9]{40}$`)
	sha256Hex = regexp.MustCompile(`^[a-f0-9]{64}$`)
	preBadge  = regexp.MustCompile(`(?i)>\s*Pre-?release\s*<`)
)

type asset struct {
	Name, Digest, State string
	Size                int64
}
type fileRecord struct {
	File, SHA256 string
	Size, Bytes  int64
}
type installer struct {
	Status, Artifact string
	Files            []fileRecord
}
type desktopManifest struct {
	Schema     string
	Commit     string `json:"source_commit"`
	Version    int    `json:"build_version"`
	Installers struct{ Windows, MacOS installer }
}
type releaseMatrix struct {
	Schema    string
	Commit    string `json:"git_commit"`
	Version   int    `json:"build_version"`
	Artifacts []fileRecord
	Nodes     []fileRecord `json:"node_artifacts"`
}
type release struct {
	Tag               string `json:"tag_name"`
	Name              string
	Draft, Prerelease *bool
	Assets            []asset
}
type selection struct {
	tag     string
	version int
	assets  map[string]asset
}

func artifactNames() (bundles, nodes, required []string) {
	for _, platform := range []string{"windows", "ubuntu", "macos", "android"} {
		ext := ".tar.gz"
		if platform == "windows" {
			ext = ".zip"
		}
		for _, arch := range []string{"x64", "arm64"} {
			for _, edition := range []string{"full", "client"} {
				bundles = append(bundles, "bezhands-"+platform+"-"+arch+"-"+edition+ext)
			}
		}
	}
	for _, os := range []string{"linux", "darwin"} {
		for _, arch := range []string{"amd64", "arm64"} {
			nodes = append(nodes, "bezhands-full-"+os+"-"+arch+".tar.gz")
		}
	}
	required = append([]string{winInstaller, winInstaller + ".sha256", winInstaller + ".build.json",
		"bezhands-checksums.txt", "bezhands-release-matrix.json", "bezhands-desktop-installers.json"}, bundles...)
	required = append(required, nodes...)
	for _, node := range nodes {
		required = append(required, node+".sha256")
	}
	return
}

func stableVersion(tag, name string) int {
	if !stableTag.MatchString(tag) || name != "Bez Hands "+tag {
		return 0
	}
	n, err := strconv.ParseInt(tag[1:], 10, 54)
	if err != nil {
		return 0
	}
	return int(n)
}

func newest(best selection, releases []release, required []string) selection {
	for _, r := range releases {
		version := stableVersion(r.Tag, r.Name)
		if version <= best.version || r.Draft == nil || *r.Draft || r.Prerelease == nil || *r.Prerelease {
			continue
		}
		uploaded := map[string]asset{}
		for _, a := range r.Assets {
			if a.State == "uploaded" && a.Size > 0 {
				uploaded[a.Name] = a
			}
		}
		complete := true
		for _, name := range required {
			if _, ok := uploaded[name]; !ok {
				complete = false
				break
			}
		}
		if complete {
			best = selection{r.Tag, version, uploaded}
		}
	}
	return best
}

func fromFeed(ctx context.Context, client *http.Client, required []string) (selection, error) {
	data, _, err := fetch(ctx, client, releaseBase+".atom", 4<<20)
	if err != nil {
		return selection{}, err
	}
	// Atom element names are lowercase.
	var atom struct {
		Entries []struct {
			ID    string `xml:"id"`
			Title string `xml:"title"`
		} `xml:"entry"`
	}
	if err := xml.Unmarshal(data, &atom); err != nil {
		return selection{}, err
	}
	var candidates []selection
	for _, entry := range atom.Entries {
		tag := entry.ID[strings.LastIndex(entry.ID, "/")+1:]
		if version := stableVersion(tag, entry.Title); version > 0 {
			candidates = append(candidates, selection{tag: tag, version: version})
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].version > candidates[j].version })
	for _, candidate := range candidates {
		tag := candidate.tag
		page, _, err := fetch(ctx, client, releaseBase+"/tag/"+tag, 4<<20)
		if err != nil {
			return selection{}, err
		}
		if !bytes.Contains(page, []byte("/releases/expanded_assets/"+tag+`"`)) || preBadge.Match(page) {
			continue
		}
		assets, _, err := fetch(ctx, client, releaseBase+"/expanded_assets/"+tag, 4<<20)
		if err != nil {
			return selection{}, err
		}
		complete := true
		for _, name := range required {
			if !bytes.Contains(assets, []byte("/releases/download/"+tag+"/"+name+`"`)) {
				complete = false
				break
			}
		}
		if complete {
			return candidate, nil
		}
	}
	return selection{}, errors.New("no complete stable release from feed")
}

func selectRelease(ctx context.Context, client *http.Client, required []string) (selection, error) {
	var best selection
	for page := 1; ; page++ {
		data, status, err := fetch(ctx, client, fmt.Sprintf("https://api.github.com/repos/%s/releases?per_page=100&page=%d", repo, page), 16<<20)
		if status == 403 || status == 429 {
			return fromFeed(ctx, client, required)
		}
		if err != nil {
			return selection{}, err
		}
		var items []release
		if json.Unmarshal(data, &items) != nil || items == nil || len(items) > 100 {
			return selection{}, errors.New("invalid release listing")
		}
		best = newest(best, items, required)
		if len(items) < 100 {
			break
		}
	}
	if best.tag == "" {
		return selection{}, errors.New("no complete stable release")
	}
	return best, nil
}

// Size is authoritative only for records that carry it in the current schema.
func matches(records []fileRecord, names []string, size func(fileRecord) int64, assets map[string]asset) bool {
	for _, name := range names {
		var n int
		for _, r := range records {
			if r.File != name {
				continue
			}
			n++
			if !sha256Hex.MatchString(r.SHA256) || (size != nil && size(r) <= 0) {
				return false
			}
			if a := assets[name]; assets != nil && (a.Digest != "sha256:"+r.SHA256 || (size != nil && size(r) != a.Size)) {
				return false
			}
		}
		if n != 1 {
			return false
		}
	}
	return true
}

func verifyRelease(selected selection, matrix releaseMatrix, manifest desktopManifest, bundles, nodes []string, mac bool) (string, bool) {
	size := func(r fileRecord) int64 { return r.Size }
	count := func(r fileRecord) int64 { return r.Bytes }
	win := manifest.Installers.Windows
	if matrix.Schema != "gptadmin.release-matrix/v2" || matrix.Version != selected.version ||
		!commitHex.MatchString(matrix.Commit) || manifest.Commit != matrix.Commit ||
		manifest.Schema != "gptadmin.desktop-installers/v1" || manifest.Version != matrix.Version ||
		len(matrix.Artifacts) != len(bundles) || !matches(matrix.Artifacts, bundles, size, selected.assets) ||
		len(matrix.Nodes) != len(nodes) || !matches(matrix.Nodes, nodes, nil, selected.assets) ||
		win.Status != "ready" || win.Artifact != winInstaller ||
		!matches(win.Files, []string{winInstaller, winInstaller + ".sha256"}, count, selected.assets) {
		return "", false
	}
	if !mac {
		return "", true
	}
	record := manifest.Installers.MacOS
	dmg := macInstaller
	switch record.Status {
	case "ready":
		dmg = "bezhands-macos-notarized.dmg"
	case "ad-hoc":
	default:
		return "", false
	}
	return dmg, record.Artifact == dmg && matches(record.Files, []string{dmg, dmg + ".sha256"}, count, selected.assets)
}

func target(ctx context.Context, client *http.Client, file string, mac bool) (string, error) {
	bundles, nodes, required := artifactNames()
	selected, err := selectRelease(ctx, client, required)
	if err != nil {
		return "", err
	}
	url := releaseBase + "/download/" + selected.tag + "/"
	var matrix releaseMatrix
	var manifest desktopManifest
	for _, item := range []struct {
		name string
		out  interface{}
	}{
		{"bezhands-release-matrix.json", &matrix},
		{"bezhands-desktop-installers.json", &manifest},
	} {
		data, _, err := fetch(ctx, client, url+item.name, 4<<20)
		if err != nil {
			return "", err
		}
		if err := json.Unmarshal(data, item.out); err != nil {
			return "", err
		}
	}
	dmg, ok := verifyRelease(selected, matrix, manifest, bundles, nodes, mac)
	if !ok {
		return "", errors.New("release manifests disagree")
	}
	if mac {
		file = dmg + strings.TrimPrefix(file, macInstaller)
	}
	return url + file, nil
}

func downloadFile(p string) (file string, mac bool, ok bool) {
	parts := strings.Split(p, "/")
	if len(parts) != 4 {
		return "", false, false
	}
	file = parts[3]
	switch parts[2] {
	case "macos":
		return file, true, file == macInstaller || file == macInstaller+".sha256"
	case "windows":
		switch file {
		case winInstaller, winInstaller + ".sha256", "bezhands-windows-x64-full.zip", "bezhands-checksums.txt":
			return file, false, true
		}
	}
	return "", false, false
}

func (s site) download(w http.ResponseWriter, r *http.Request) {
	file, mac, ok := downloadFile(r.URL.Path)
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	url, err := target(ctx, s.http, file, mac)
	if err != nil {
		if !mac {
			w.Header().Set("Retry-After", "60")
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		if !mac && r.Method == http.MethodGet {
			_, _ = fmt.Fprint(w, "Windows download temporarily unavailable")
		}
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Location", url)
	w.WriteHeader(http.StatusFound)
}
