package plugin

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Market: discover plugins from a curated index (a JSON file in a Git
// repo) or straight from GitHub, preview their manifest and permissions,
// then install with one click. Recipe/command plugins are pure data —
// named shell commands assh runs itself through risk grading and
// approval — so they never hold credentials. Process plugins keep the
// existing stdio protocol and install disabled until reviewed.

type PluginCommand struct {
	Name        string `json:"name"`
	Usage       string `json:"usage,omitempty"`
	Description string `json:"description,omitempty"`
	Risk        string `json:"risk,omitempty"`
	Command     string `json:"command"`
}

type Permissions struct {
	Network    []string `json:"network,omitempty"`
	Filesystem string   `json:"filesystem,omitempty"`
	Secrets    string   `json:"secrets,omitempty"`
	Hosts      string   `json:"hosts,omitempty"`
}

// Source identifies where a plugin comes from on GitHub.
type Source struct {
	Repo   string `json:"repo"` // owner/name
	Ref    string `json:"ref,omitempty"`
	Subdir string `json:"subdir,omitempty"`
	SHA256 string `json:"sha256,omitempty"` // of the downloaded tarball, when pinned
}

func (s Source) String() string {
	out := s.Repo
	if s.Ref != "" {
		out += "@" + s.Ref
	}
	if s.Subdir != "" {
		out += "/" + s.Subdir
	}
	return out
}

type IndexEntry struct {
	ID          string      `json:"id"`
	Name        string      `json:"name"`
	Version     string      `json:"version"`
	Description string      `json:"description"`
	Author      string      `json:"author,omitempty"`
	Type        string      `json:"type,omitempty"` // recipe | command | tool
	Tags        []string    `json:"tags,omitempty"`
	Source      Source      `json:"source"`
	Permissions Permissions `json:"permissions,omitempty"`
	Commands    []string    `json:"commands,omitempty"` // slash command names, for display
	Stars       int         `json:"stars,omitempty"`
	Installed   string      `json:"installed,omitempty"` // installed version, filled by server
}

type Index struct {
	Plugins []IndexEntry `json:"plugins"`
}

const DefaultIndexURL = "https://raw.githubusercontent.com/oulanxian/assh/main/plugins-index.json"

var (
	pluginIDRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,63}$`)
	repoRE     = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
)

// ParseSource accepts owner/repo, owner/repo@ref, a github.com URL, or a
// /tree/<ref>/<subdir> URL.
func ParseSource(text string) (Source, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return Source{}, fmt.Errorf("缺少插件来源")
	}
	if strings.Contains(text, "github.com") {
		u, err := url.Parse(text)
		if err != nil {
			return Source{}, fmt.Errorf("无法解析 URL")
		}
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) < 2 {
			return Source{}, fmt.Errorf("URL 里没有 owner/repo")
		}
		src := Source{Repo: parts[0] + "/" + strings.TrimSuffix(parts[1], ".git"), Ref: "main"}
		if len(parts) >= 4 && parts[2] == "tree" {
			src.Ref = parts[3]
			if len(parts) > 4 {
				src.Subdir = path.Join(parts[4:]...)
			}
		}
		return src, nil
	}
	src := Source{Ref: "main"}
	rest := text
	if i := strings.Index(rest, "@"); i >= 0 {
		src.Ref = rest[i+1:]
		rest = rest[:i]
		if j := strings.Index(src.Ref, "/"); j >= 0 {
			src.Subdir = src.Ref[j+1:]
			src.Ref = src.Ref[:j]
		}
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 2 {
		return Source{}, fmt.Errorf("格式应为 owner/repo 或 GitHub URL")
	}
	src.Repo = parts[0] + "/" + strings.TrimSuffix(parts[1], ".git")
	if len(parts) > 2 && src.Subdir == "" {
		src.Subdir = path.Join(parts[2:]...)
	}
	if !repoRE.MatchString(src.Repo) {
		return Source{}, fmt.Errorf("仓库名不合法: %s", src.Repo)
	}
	return src, nil
}

func (m *Manager) httpClient() *http.Client {
	if m.HTTP != nil {
		return m.HTTP
	}
	return &http.Client{Timeout: 60 * time.Second}
}

func (m *Manager) base(kind string) string {
	switch kind {
	case "raw":
		if m.RawBase != "" {
			return m.RawBase
		}
		return "https://raw.githubusercontent.com"
	case "codeload":
		if m.CodeloadBase != "" {
			return m.CodeloadBase
		}
		return "https://codeload.github.com"
	case "api":
		if m.APIBase != "" {
			return m.APIBase
		}
		return "https://api.github.com"
	}
	return ""
}

func (m *Manager) get(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "assh-plugin-market")
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := m.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("GET %s -> %s", url, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

// FetchIndex loads the curated plugin index.
func (m *Manager) FetchIndex(ctx context.Context, indexURL string) (*Index, error) {
	if indexURL == "" {
		indexURL = os.Getenv("ASSH_PLUGIN_INDEX")
	}
	if indexURL == "" {
		indexURL = DefaultIndexURL
	}
	b, err := m.get(ctx, indexURL, 4<<20)
	if err != nil {
		return nil, err
	}
	var idx Index
	if err := json.Unmarshal(b, &idx); err != nil {
		return nil, fmt.Errorf("索引格式无效: %w", err)
	}
	return &idx, nil
}

// SearchGitHub finds repositories tagged with the assh-plugin topic.
func (m *Manager) SearchGitHub(ctx context.Context, query string) ([]IndexEntry, error) {
	q := "topic:assh-plugin"
	if strings.TrimSpace(query) != "" {
		q += " " + strings.TrimSpace(query)
	}
	u := m.base("api") + "/search/repositories?per_page=20&q=" + url.QueryEscape(q)
	b, err := m.get(ctx, u, 4<<20)
	if err != nil {
		return nil, err
	}
	var res struct {
		Items []struct {
			FullName    string `json:"full_name"`
			Description string `json:"description"`
			Stars       int    `json:"stargazers_count"`
			Owner       struct {
				Login string `json:"login"`
			} `json:"owner"`
			DefaultBranch string `json:"default_branch"`
		} `json:"items"`
	}
	if err := json.Unmarshal(b, &res); err != nil {
		return nil, err
	}
	out := make([]IndexEntry, 0, len(res.Items))
	for _, it := range res.Items {
		ref := it.DefaultBranch
		if ref == "" {
			ref = "main"
		}
		out = append(out, IndexEntry{
			ID:          strings.ToLower(strings.Split(it.FullName, "/")[1]),
			Name:        it.FullName,
			Description: it.Description,
			Author:      it.Owner.Login,
			Stars:       it.Stars,
			Source:      Source{Repo: it.FullName, Ref: ref},
		})
	}
	return out, nil
}

// Preview fetches only the manifest, so the user sees permissions and
// commands before anything is downloaded or executed.
func (m *Manager) Preview(ctx context.Context, src Source) (*Manifest, error) {
	ref := src.Ref
	if ref == "" {
		ref = "main"
	}
	p := "plugin.json"
	if src.Subdir != "" {
		p = path.Join(src.Subdir, p)
	}
	u := fmt.Sprintf("%s/%s/%s/%s", m.base("raw"), src.Repo, ref, p)
	b, err := m.get(ctx, u, 1<<20)
	if err != nil {
		return nil, fmt.Errorf("读取 plugin.json 失败（仓库根目录或子目录需有 plugin.json）: %w", err)
	}
	var mf Manifest
	if err := json.Unmarshal(b, &mf); err != nil {
		return nil, fmt.Errorf("plugin.json 无效: %w", err)
	}
	if err := ValidateManifest(&mf); err != nil {
		return nil, err
	}
	mf.Source = src
	return &mf, nil
}

func ValidateManifest(mf *Manifest) error {
	if !pluginIDRE.MatchString(mf.ID) {
		return fmt.Errorf("插件 id 不合法（小写字母、数字、连字符）: %q", mf.ID)
	}
	if mf.Type == "" {
		if len(mf.Commands) > 0 {
			mf.Type = "command"
		} else {
			mf.Type = "tool"
		}
	}
	switch mf.Type {
	case "recipe", "command":
		if len(mf.Commands) == 0 {
			return fmt.Errorf("%s 插件至少要声明一个命令", mf.Type)
		}
		for _, c := range mf.Commands {
			if !pluginIDRE.MatchString(c.Name) || strings.TrimSpace(c.Command) == "" {
				return fmt.Errorf("命令声明不合法: %+v", c)
			}
		}
	case "tool":
		if len(mf.Command) == 0 {
			return fmt.Errorf("tool 插件缺少 command（启动命令）")
		}
	default:
		return fmt.Errorf("未知插件类型: %s", mf.Type)
	}
	return nil
}

const (
	maxTarballBytes = 32 << 20
	maxExtractBytes = 64 << 20
	maxExtractFiles = 2000
)

// Install downloads the repo tarball, verifies it, and atomically swaps
// the plugin directory in. The previous version is kept as a hidden
// backup so a bad update can be rolled back by hand.
func (m *Manager) Install(ctx context.Context, src Source) (*Manifest, error) {
	ref := src.Ref
	if ref == "" {
		ref = "main"
	}
	u := fmt.Sprintf("%s/%s/tar.gz/%s", m.base("codeload"), src.Repo, ref)
	raw, err := m.get(ctx, u, maxTarballBytes+1)
	if err != nil {
		return nil, err
	}
	if len(raw) > maxTarballBytes {
		return nil, fmt.Errorf("插件包超过 %d MB 上限", maxTarballBytes>>20)
	}
	if src.SHA256 != "" {
		sum := sha256.Sum256(raw)
		if hex.EncodeToString(sum[:]) != strings.ToLower(src.SHA256) {
			return nil, fmt.Errorf("sha256 校验失败，拒绝安装")
		}
	}
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp(m.dir, ".install-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	root, err := extractTarball(raw, tmp)
	if err != nil {
		return nil, err
	}
	pluginDir := root
	if src.Subdir != "" {
		pluginDir = filepath.Join(root, filepath.FromSlash(src.Subdir))
	}
	b, err := os.ReadFile(filepath.Join(pluginDir, "plugin.json"))
	if err != nil {
		return nil, fmt.Errorf("包里没有 plugin.json（%s）", src.Subdir)
	}
	var mf Manifest
	if err := json.Unmarshal(b, &mf); err != nil {
		return nil, fmt.Errorf("plugin.json 无效: %w", err)
	}
	if err := ValidateManifest(&mf); err != nil {
		return nil, err
	}
	// Record provenance next to the manifest.
	prov, _ := json.MarshalIndent(map[string]any{
		"source": src, "installedAt": time.Now().UTC().Format(time.RFC3339),
	}, "", "  ")
	_ = os.WriteFile(filepath.Join(pluginDir, ".assh-source.json"), prov, 0o600)

	dest := filepath.Join(m.dir, mf.ID)
	backup := filepath.Join(m.dir, ".bak-"+mf.ID)
	_ = os.RemoveAll(backup)
	if _, err := os.Stat(dest); err == nil {
		if err := os.Rename(dest, backup); err != nil {
			return nil, err
		}
	}
	if err := os.Rename(pluginDir, dest); err != nil {
		_ = os.Rename(backup, dest) // roll back
		return nil, err
	}
	mf.Dir = dest
	mf.Source = src
	m.Discover()
	return &mf, nil
}

// Uninstall removes a plugin directory. Only ids that resolve inside the
// plugin dir are accepted.
func (m *Manager) Uninstall(id string) error {
	if !pluginIDRE.MatchString(id) {
		return fmt.Errorf("插件 id 不合法")
	}
	dest := filepath.Join(m.dir, id)
	if filepath.Dir(dest) != filepath.Clean(m.dir) {
		return fmt.Errorf("路径不合法")
	}
	if _, err := os.Stat(filepath.Join(dest, "plugin.json")); err != nil {
		return fmt.Errorf("插件不存在")
	}
	if err := os.RemoveAll(dest); err != nil {
		return err
	}
	_ = os.RemoveAll(filepath.Join(m.dir, ".bak-"+id))
	m.Discover()
	return nil
}

// extractTarball unpacks a GitHub tarball (single top-level directory)
// into tmp and returns that top-level path. Path traversal, symlinks and
// oversized payloads are rejected.
func extractTarball(raw []byte, tmp string) (string, error) {
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return "", fmt.Errorf("不是有效的 tar.gz: %w", err)
	}
	tr := tar.NewReader(gz)
	var root string
	var total int64
	files := 0
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		if hdr.Typeflag == tar.TypeXGlobalHeader || hdr.Typeflag == tar.TypeXHeader {
			continue // pax headers precede the real entries in GitHub tarballs
		}
		name := path.Clean(hdr.Name)
		if name == "." || strings.HasPrefix(name, "../") || path.IsAbs(name) {
			return "", fmt.Errorf("包内路径不合法: %s", hdr.Name)
		}
		parts := strings.Split(name, "/")
		if root == "" {
			root = parts[0]
		} else if parts[0] != root {
			return "", fmt.Errorf("包结构异常：多个顶层目录")
		}
		target := filepath.Join(tmp, filepath.FromSlash(name))
		if !strings.HasPrefix(target, filepath.Clean(tmp)+string(os.PathSeparator)) && target != filepath.Join(tmp, root) {
			return "", fmt.Errorf("包内路径越界: %s", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return "", err
			}
		case tar.TypeReg:
			files++
			if files > maxExtractFiles {
				return "", fmt.Errorf("包内文件过多")
			}
			total += hdr.Size
			if total > maxExtractBytes {
				return "", fmt.Errorf("解压后超过 %d MB 上限", maxExtractBytes>>20)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return "", err
			}
			mode := os.FileMode(hdr.Mode) & 0o777
			if mode == 0 {
				mode = 0o644
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return "", err
			}
			if _, err := io.Copy(f, io.LimitReader(tr, maxExtractBytes)); err != nil {
				f.Close()
				return "", err
			}
			f.Close()
		default:
			// symlinks, devices, etc. are skipped, never created
			continue
		}
	}
	if root == "" {
		return "", fmt.Errorf("空包")
	}
	return filepath.Join(tmp, root), nil
}
