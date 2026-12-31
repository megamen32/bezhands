package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	matrixSchema  = "gptadmin.release-matrix/v2"
	matrixName    = "bezhands-release-matrix.json"
	checksumsName = "bezhands-checksums.txt"
	maxMatrix     = 4 << 20
	maxMetadata   = 8 << 20
)

// releaseRepo is where releases are published; GPTADMIN_RELEASES_URL points
// a mirror with the same /releases.atom and /releases/download layout.
var releaseRepo = "https://github.com/megamen32/bezhands"

var (
	metadataClient = &http.Client{Timeout: 45 * time.Second}
	packageClient  = &http.Client{Timeout: 15 * time.Minute}
)

type artifact struct {
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type releaseMatrix struct {
	Schema       string     `json:"schema"`
	BuildVersion int        `json:"build_version"`
	GitCommit    string     `json:"git_commit"`
	Artifacts    []artifact `json:"artifacts"`
}

// localPath reports the plain path or file:// path behind a package source.
func localPath(source string) (string, bool) {
	value := strings.TrimSpace(source)
	if value == "" {
		return "", false
	}
	if strings.HasPrefix(value, "file://") {
		parsed, err := url.Parse(value)
		if err != nil || (parsed.Host != "" && parsed.Host != "localhost") {
			return "", false
		}
		decoded, err := url.PathUnescape(parsed.Path)
		return decoded, err == nil
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "" {
		return "", false
	}
	if strings.HasPrefix(value, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			value = filepath.Join(home, value[2:])
		}
	}
	return value, true
}

func artifactName(source string) string {
	if local, ok := localPath(source); ok {
		return filepath.Base(local)
	}
	parsed, err := url.Parse(source)
	if err != nil {
		return ""
	}
	return path.Base(parsed.Path)
}

// fetch copies a package (http, https, file:// or a path) into dest through
// a temporary file, refusing bodies over limit bytes.
func fetch(source, dest string, limit int64, client *http.Client) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), "."+filepath.Base(dest)+".*.part")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = copySource(source, tmp, limit, client)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dest)
}

func copySource(source string, dst io.Writer, limit int64, client *http.Client) (int64, error) {
	if local, ok := localPath(source); ok {
		file, err := os.Open(local)
		if err != nil {
			return 0, err
		}
		defer file.Close()
		size, err := io.Copy(dst, io.LimitReader(file, limit+1))
		if err != nil {
			return 0, err
		}
		if size > limit {
			return 0, fmt.Errorf("%s exceeds the size limit", local)
		}
		return size, nil
	}
	response, err := client.Get(source)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("download failed: %s (HTTP %d)", source, response.StatusCode)
	}
	size, err := io.Copy(dst, io.LimitReader(response.Body, limit+1))
	if err != nil {
		return 0, err
	}
	if size > limit {
		return 0, fmt.Errorf("%s exceeds the size limit", source)
	}
	return size, nil
}

func fetchBytes(source string, limit int64) ([]byte, error) {
	var buffer bytes.Buffer
	_, err := copySource(source, &buffer, limit, metadataClient)
	return buffer.Bytes(), err
}

func fileSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

var releaseVersionInURL = regexp.MustCompile(`^/download/v([1-9][0-9]*)/`)

// matrixSource is where the digest of a package is published: an explicit
// URL, the sibling of a local package, or the package's own directory.
func matrixSource(packageSource string) string {
	if explicit := strings.TrimSpace(os.Getenv("GPTADMIN_RELEASE_MATRIX_URL")); explicit != "" {
		return explicit
	}
	if local, ok := localPath(packageSource); ok {
		return filepath.Join(filepath.Dir(local), matrixName)
	}
	parsed, err := url.Parse(packageSource)
	if err != nil {
		return ""
	}
	parsed.Path = path.Dir(parsed.Path) + "/" + matrixName
	return parsed.String()
}

// releaseMatrixFor loads the published matrix of a package and binds it to
// the release the package URL names.
func releaseMatrixFor(packageSource string) (releaseMatrix, error) {
	var matrix releaseMatrix
	source := matrixSource(packageSource)
	if source == "" {
		return matrix, errors.New("cannot locate the release matrix")
	}
	data, err := fetchBytes(source, maxMatrix)
	if err != nil {
		return matrix, fmt.Errorf("release matrix unavailable: %w", err)
	}
	if err := json.Unmarshal(data, &matrix); err != nil {
		return matrix, errors.New("invalid release matrix")
	}
	if matrix.Schema != matrixSchema || !isHex(matrix.GitCommit, 40) {
		return matrix, errors.New("invalid release matrix: unknown schema or git commit")
	}
	parsed, _ := url.Parse(packageSource)
	if match := releaseVersionInURL.FindStringSubmatch(parsed.Path); match != nil && matrix.BuildVersion != atoi(match[1]) {
		return matrix, fmt.Errorf("release matrix does not match the selected release v%s", match[1])
	}
	return matrix, nil
}

// artifactFor returns the one published entry of a file.
func (m releaseMatrix) artifactFor(name string) (artifact, error) {
	found := artifact{}
	count := 0
	for _, item := range m.Artifacts {
		if item.File == name {
			found, count = item, count+1
		}
	}
	if count != 1 || !isHex(found.SHA256, 64) || found.Size < 1 {
		return artifact{}, fmt.Errorf("release matrix has no verified entry for %s", name)
	}
	return found, nil
}

// verifyFile checks a downloaded package against its published size and digest.
func verifyFile(file string, published artifact) error {
	info, err := os.Stat(file)
	if err != nil {
		return err
	}
	if info.Size() != published.Size {
		return fmt.Errorf("package size mismatch for %s (published %d, got %d)", published.File, published.Size, info.Size())
	}
	actual, err := fileSHA256(file)
	if err != nil {
		return err
	}
	if actual != published.SHA256 {
		return fmt.Errorf("package SHA-256 mismatch for %s", published.File)
	}
	return nil
}

// bundleName is the user-facing release bundle of an edition for this host.
func bundleName(edition string) string {
	platform := map[string]string{"linux": "ubuntu", "darwin": "macos"}[runtime.GOOS]
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[runtime.GOARCH]
	return fmt.Sprintf("bezhands-%s-%s-%s.tar.gz", platform, arch, edition)
}

// requiredReleaseAssets lists what a published release must carry before the
// installer picks it: the same set deploy/install.sh requires.
func requiredReleaseAssets() []string {
	var names []string
	for _, item := range [][2]string{{"windows", "zip"}, {"macos", "tar.gz"}, {"ubuntu", "tar.gz"}, {"android", "tar.gz"}} {
		for _, arch := range []string{"x64", "arm64"} {
			for _, edition := range []string{"full", "client"} {
				names = append(names, fmt.Sprintf("bezhands-%s-%s-%s.%s", item[0], arch, edition, item[1]))
			}
		}
	}
	for _, item := range [][2]string{{"linux", "amd64"}, {"linux", "arm64"}, {"darwin", "amd64"}, {"darwin", "arm64"}} {
		name := fmt.Sprintf("bezhands-full-%s-%s.tar.gz", item[0], item[1])
		names = append(names, name, name+".sha256")
	}
	return append(names, checksumsName, matrixName, "bezhands-desktop-installers.json",
		"bezhands-setup.exe", "bezhands-setup.exe.sha256", "bezhands-setup.exe.build.json")
}

var (
	feedTagID   = regexp.MustCompile(`^tag:github[.]com,[0-9]+:Repository/[0-9]+/(v[1-9][0-9]*)$`)
	preRelease  = regexp.MustCompile(`>\s*Pre-?release\s*<`)
	feedVersion = regexp.MustCompile(`^v([1-9][0-9]*)$`)
)

func feedVersions(body []byte) ([]int, error) {
	lower := bytes.ToLower(body)
	notAtom := errors.New("invalid release feed: not an Atom feed")
	if bytes.Contains(lower, []byte("<!doctype")) || bytes.Contains(lower, []byte("<!entity")) {
		return nil, notAtom
	}
	decoder := xml.NewDecoder(bytes.NewReader(body))
	var start xml.StartElement
	for start.Name.Local == "" {
		token, err := decoder.Token()
		if err != nil {
			return nil, fmt.Errorf("invalid release feed: %w", err)
		}
		if element, ok := token.(xml.StartElement); ok {
			start = element
		}
	}
	if start.Name.Local != "feed" || start.Name.Space != "http://www.w3.org/2005/Atom" {
		return nil, notAtom
	}
	var feed struct {
		Entries []struct {
			ID string `xml:"id"`
		} `xml:"entry"`
	}
	if err := decoder.DecodeElement(&feed, &start); err != nil {
		return nil, fmt.Errorf("invalid release feed: %w", err)
	}
	seen := map[int]bool{}
	var versions []int
	for _, entry := range feed.Entries {
		if match := feedTagID.FindStringSubmatch(strings.TrimSpace(entry.ID)); match != nil {
			version := atoi(match[1][1:])
			if !seen[version] {
				seen[version] = true
				versions = append(versions, version)
			}
		}
	}
	return versions, nil
}

// releaseOrder puts the release right after the installed one first; a
// release accepts only its predecessor, so an old host moves one at a time.
func releaseOrder(versions []int, installed int) []int {
	sort.Sort(sort.Reverse(sort.IntSlice(versions)))
	if installed <= 0 {
		return versions
	}
	var newer, older []int
	for _, version := range versions {
		if version > installed {
			newer = append(newer, version)
		} else {
			older = append(older, version)
		}
	}
	sort.Ints(newer)
	return append(newer, older...)
}

// resolveRelease returns the newest complete published release, or the one
// right after the installed build when a newer one exists. newest is the
// highest published number, so the caller can name the remaining distance.
func resolveRelease(repo string, installed int) (version, newest int, err error) {
	body, err := fetchBytes(strings.TrimRight(repo, "/")+"/releases.atom", 1<<20)
	if err != nil {
		return 0, 0, fmt.Errorf("release feed unavailable: %w", err)
	}
	versions, err := feedVersions(body)
	if err != nil {
		return 0, 0, err
	}
	if len(versions) == 0 {
		return 0, 0, errors.New("no published full release was found")
	}
	for _, candidate := range versions {
		if candidate > newest {
			newest = candidate
		}
	}
	for _, candidate := range releaseOrder(versions, installed) {
		if releaseComplete(repo, candidate) {
			return candidate, newest, nil
		}
	}
	return 0, newest, errors.New("no published full release was found")
}

func releaseComplete(repo string, version int) bool {
	tag := "v" + strconv.Itoa(version)
	page, err := fetchBytes(repo+"/releases/tag/"+tag, maxMetadata)
	if err != nil || !strings.Contains(string(page), "/releases/expanded_assets/"+tag+`"`) || preRelease.Match(page) {
		return false
	}
	assets, err := fetchBytes(repo+"/releases/expanded_assets/"+tag, maxMetadata)
	if err != nil {
		return false
	}
	for _, name := range requiredReleaseAssets() {
		// GitHub writes href="/<owner>/<repo>/releases/download/<tag>/<name>": only the closing quote is fixed.
		if !strings.Contains(string(assets), `/releases/download/`+tag+`/`+name+`"`) {
			return false
		}
	}
	return true
}

// extractTar unpacks a release bundle under dir, refusing links, devices and
// member paths that would escape dir.
func extractTar(archive, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	gzipReader, err := gzip.NewReader(file)
	if err != nil {
		return fmt.Errorf("invalid package %s: %w", archive, err)
	}
	reader := tar.NewReader(gzipReader)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("invalid package %s: %w", archive, err)
		}
		name := path.Clean(filepath.ToSlash(header.Name))
		if name == "." {
			continue
		}
		if strings.HasPrefix(name, "../") || name == ".." || strings.HasPrefix(name, "/") {
			return fmt.Errorf("unsafe member path in package: %s", header.Name)
		}
		switch header.Typeflag {
		case tar.TypeDir:
			err = root.MkdirAll(name, 0o755)
		case tar.TypeReg:
			err = extractFile(root, name, header, reader)
		default:
			return fmt.Errorf("unsupported member in package: %s", header.Name)
		}
		if err != nil {
			return err
		}
	}
}

func extractFile(root *os.Root, name string, header *tar.Header, reader io.Reader) error {
	if err := root.MkdirAll(path.Dir(name), 0o755); err != nil {
		return err
	}
	file, err := root.OpenFile(name, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.CopyN(file, reader, header.Size); err != nil {
		file.Close()
		return fmt.Errorf("truncated member in package: %s", name)
	}
	if err := file.Close(); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if header.Mode&0o111 != 0 {
		mode = 0o755
	}
	return root.Chmod(name, mode)
}
