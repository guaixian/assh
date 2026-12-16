package plugin

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func makeTarball(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

const testManifest = `{"id":"demo-ops","name":"Demo","version":"1.0.0","type":"command",
"description":"demo","permissions":{"secrets":"none"},
"commands":[{"name":"demo-up","description":"uptime","risk":"safe","command":"uptime"}]}`

func TestParseSource(t *testing.T) {
	cases := map[string]Source{
		"owner/repo":                    {Repo: "owner/repo", Ref: "main"},
		"owner/repo@v2":                 {Repo: "owner/repo", Ref: "v2"},
		"https://github.com/owner/repo": {Repo: "owner/repo", Ref: "main"},
		"https://github.com/owner/repo/tree/dev/packs/x": {Repo: "owner/repo", Ref: "dev", Subdir: "packs/x"},
		"oulanxian/assh/examples/plugins/k8s-ops":         {Repo: "oulanxian/assh", Ref: "main", Subdir: "examples/plugins/k8s-ops"},
	}
	for in, want := range cases {
		got, err := ParseSource(in)
		if err != nil || got != want {
			t.Errorf("%q: got %+v err %v, want %+v", in, got, err, want)
		}
	}
}

func TestInstallPreviewUninstall(t *testing.T) {
	tarball := makeTarball(t, map[string]string{
		"repo-main/packs/demo/plugin.json": testManifest,
		"repo-main/README.md":              "hi",
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/owner/repo/main/packs/demo/plugin.json":
			w.Write([]byte(testManifest))
		case r.URL.Path == "/owner/repo/tar.gz/main":
			w.Write(tarball)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	m := NewManager(dir)
	m.RawBase = srv.URL
	m.CodeloadBase = srv.URL
	src := Source{Repo: "owner/repo", Ref: "main", Subdir: "packs/demo"}

	mf, err := m.Preview(context.Background(), src)
	if err != nil || mf.ID != "demo-ops" {
		t.Fatalf("preview: %+v %v", mf, err)
	}
	mf, err = m.Install(context.Background(), src)
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "demo-ops", "plugin.json")); err != nil {
		t.Fatal("installed manifest missing", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "demo-ops", ".assh-source.json")); err != nil {
		t.Fatal("provenance missing", err)
	}
	// reinstall (update path) keeps a backup
	if _, err := m.Install(context.Background(), src); err != nil {
		t.Fatalf("reinstall: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".bak-demo-ops", "plugin.json")); err != nil {
		t.Fatal("backup missing after update")
	}
	if err := m.Uninstall("demo-ops"); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "demo-ops")); !os.IsNotExist(err) {
		t.Fatal("plugin dir still exists")
	}
	if err := m.Uninstall("../etc"); err == nil {
		t.Fatal("path traversal uninstall accepted")
	}
}

func TestExtractRejectsTraversal(t *testing.T) {
	raw := makeTarball(t, map[string]string{"../evil.txt": "x"})
	if _, err := extractTarball(raw, t.TempDir()); err == nil {
		t.Fatal("traversal tarball accepted")
	}
}
