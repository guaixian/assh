// Package update implements manual self-update from GitHub Releases:
// check the latest release, download the archive for this OS/arch,
// verify it against SHA256SUMS.txt, and atomically replace the running
// binary (the "kernel"). The daemon supervisor (assh daemon) restarts
// the child after a swap; without a supervisor the process re-execs
// itself. The previous binary is kept as <exe>.bak for rollback.
package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const Repo = "oulanxian/assh"

// ExitRestart is the exit code a supervised child uses after swapping
// its binary: the daemon restarts it immediately with the new kernel.
const ExitRestart = 42

type Release struct {
	Version     string `json:"version"` // without leading v
	Tag         string `json:"tag"`
	Name        string `json:"name"`
	Notes       string `json:"notes"`
	PublishedAt string `json:"publishedAt"`
	HTMLURL     string `json:"htmlUrl"`
	AssetName   string `json:"assetName"`
	AssetURL    string `json:"-"`
	SumsURL     string `json:"-"`
}

type Status struct {
	Current   string   `json:"current"`
	Latest    *Release `json:"latest,omitempty"`
	Available bool     `json:"available"`
	CheckedAt string   `json:"checkedAt"`
	Error     string   `json:"error,omitempty"`
}

type Checker struct {
	APIBase string // overridable in tests
	HTTP    *http.Client
	GOOS    string
	GOARCH  string
}

func (c *Checker) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func (c *Checker) downloadClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	// Archives are tens of MB; the 30s check timeout would kill them
	// on slow links.
	return &http.Client{Timeout: 10 * time.Minute}
}

func (c *Checker) apiBase() string {
	if c.APIBase != "" {
		return c.APIBase
	}
	if v := os.Getenv("ASSH_UPDATE_API"); v != "" {
		return v
	}
	return "https://api.github.com"
}

func (c *Checker) goos() string {
	if c.GOOS != "" {
		return c.GOOS
	}
	return runtime.GOOS
}

func (c *Checker) goarch() string {
	if c.GOARCH != "" {
		return c.GOARCH
	}
	return runtime.GOARCH
}

// AssetName matches the release workflow's archive naming:
// assh_<version>_<os>_<arch>.tar.gz (zip on Windows).
func (c *Checker) AssetName(version string) string {
	ext := "tar.gz"
	if c.goos() == "windows" {
		ext = "zip"
	}
	return fmt.Sprintf("assh_%s_%s_%s.%s", version, c.goos(), c.goarch(), ext)
}

func CompareVersions(a, b string) int {
	pa, pb := parseVersion(a), parseVersion(b)
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			if pa[i] < pb[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

func parseVersion(v string) [3]int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	var out [3]int
	for i, p := range strings.Split(v, ".") {
		if i > 2 {
			break
		}
		out[i], _ = strconv.Atoi(p)
	}
	return out
}

// Check fetches the latest GitHub release and compares it to current.
func (c *Checker) Check(ctx context.Context, current string) Status {
	st := Status{Current: current, CheckedAt: time.Now().UTC().Format(time.RFC3339)}
	rel, err := c.latest(ctx)
	if err != nil {
		st.Error = err.Error()
		return st
	}
	st.Latest = rel
	st.Available = CompareVersions(rel.Version, current) > 0
	return st
}

func (c *Checker) latest(ctx context.Context) (*Release, error) {
	url := c.apiBase() + "/repos/" + Repo + "/releases/latest"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "assh-updater")
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := c.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("GitHub 返回 %s（可能触发了未认证限流，稍后再试）", resp.Status)
	}
	var raw struct {
		TagName     string `json:"tag_name"`
		Name        string `json:"name"`
		Body        string `json:"body"`
		PublishedAt string `json:"published_at"`
		HTMLURL     string `json:"html_url"`
		Assets      []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&raw); err != nil {
		return nil, err
	}
	rel := &Release{
		Version:     strings.TrimPrefix(raw.TagName, "v"),
		Tag:         raw.TagName,
		Name:        raw.Name,
		Notes:       raw.Body,
		PublishedAt: raw.PublishedAt,
		HTMLURL:     raw.HTMLURL,
	}
	rel.AssetName = c.AssetName(rel.Version)
	for _, a := range raw.Assets {
		if a.Name == rel.AssetName {
			rel.AssetURL = a.URL
		}
		if a.Name == "SHA256SUMS.txt" {
			rel.SumsURL = a.URL
		}
	}
	if rel.AssetURL == "" {
		return nil, fmt.Errorf("最新版 %s 没有适用于 %s/%s 的安装包（%s）", rel.Tag, c.goos(), c.goarch(), rel.AssetName)
	}
	return rel, nil
}

func (c *Checker) download(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "assh-updater")
	resp, err := c.downloadClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("下载失败: %s", resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

// Apply downloads the release archive, verifies SHA256, extracts the
// binary and swaps it over exePath. The old binary becomes exePath.bak.
func (c *Checker) Apply(ctx context.Context, rel *Release, exePath string) error {
	archive, err := c.download(ctx, rel.AssetURL, 128<<20)
	if err != nil {
		return err
	}
	if rel.SumsURL == "" {
		return fmt.Errorf("发布包缺少 SHA256SUMS.txt，拒绝无校验更新")
	}
	sums, err := c.download(ctx, rel.SumsURL, 1<<20)
	if err != nil {
		return err
	}
	if err := verifySum(sums, rel.AssetName, archive); err != nil {
		return err
	}
	binName := "assh"
	if c.goos() == "windows" {
		binName = "assh.exe"
	}
	bin, err := extractBinary(archive, rel.AssetName, binName)
	if err != nil {
		return err
	}
	if len(bin) < 1<<20 {
		return fmt.Errorf("解压出的程序异常小（%d 字节），拒绝替换", len(bin))
	}
	return swapBinary(exePath, bin)
}

func verifySum(sums []byte, asset string, archive []byte) error {
	sum := sha256.Sum256(archive)
	got := hex.EncodeToString(sum[:])
	for _, line := range strings.Split(string(sums), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && strings.TrimPrefix(fields[1], "*") == asset {
			if strings.EqualFold(fields[0], got) {
				return nil
			}
			return fmt.Errorf("SHA256 校验失败，拒绝更新")
		}
	}
	return fmt.Errorf("SHA256SUMS.txt 里没有 %s，拒绝更新", asset)
}

func extractBinary(archive []byte, assetName, binName string) ([]byte, error) {
	if strings.HasSuffix(assetName, ".zip") {
		zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
		if err != nil {
			return nil, err
		}
		for _, f := range zr.File {
			if filepath.Base(f.Name) == binName {
				rc, err := f.Open()
				if err != nil {
					return nil, err
				}
				defer rc.Close()
				return io.ReadAll(io.LimitReader(rc, 256<<20))
			}
		}
		return nil, fmt.Errorf("压缩包里没有 %s", binName)
	}
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag == tar.TypeReg && filepath.Base(hdr.Name) == binName {
			return io.ReadAll(io.LimitReader(tr, 256<<20))
		}
	}
	return nil, fmt.Errorf("压缩包里没有 %s", binName)
}

// swapBinary replaces exePath with bin. Renaming the running binary is
// allowed on both Unix and Windows; the new file then takes its place.
func swapBinary(exePath string, bin []byte) error {
	dir := filepath.Dir(exePath)
	tmp, err := os.CreateTemp(dir, ".assh-update-*")
	if err != nil {
		return fmt.Errorf("无法在程序目录写入（权限不足？）: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(bin); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o755); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	bak := exePath + ".bak"
	_ = os.Remove(bak)
	if err := os.Rename(exePath, bak); err != nil {
		return fmt.Errorf("备份旧程序失败: %w", err)
	}
	if err := os.Rename(tmpName, exePath); err != nil {
		_ = os.Rename(bak, exePath) // roll back
		return fmt.Errorf("替换程序失败，已回滚: %w", err)
	}
	return nil
}

// Restart relaunches the (new) binary. Under the daemon supervisor it
// exits with ExitRestart and the supervisor starts the new kernel;
// standalone it re-execs in place (spawn+exit on Windows).
func Restart() {
	if os.Getenv("ASSH_SUPERVISED") == "1" {
		os.Exit(ExitRestart)
	}
	exe, err := os.Executable()
	if err != nil {
		os.Exit(ExitRestart)
	}
	if runtime.GOOS == "windows" {
		cmd := exec.Command(exe, os.Args[1:]...)
		cmd.Stdout, cmd.Stderr, cmd.Stdin = os.Stdout, os.Stderr, os.Stdin
		_ = cmd.Start()
		os.Exit(0)
	}
	_ = syscall.Exec(exe, os.Args, os.Environ())
	os.Exit(ExitRestart)
}
