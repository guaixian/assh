package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.2.0", "1.2.0", 0}, {"1.2.0", "1.10.0", -1}, {"v2.0.0", "1.9.9", 1},
		{"1.0.0", "0.2.0", 1}, {"1.2", "1.2.0", 0},
	}
	for _, c := range cases {
		if got := CompareVersions(c.a, c.b); got != c.want {
			t.Errorf("CompareVersions(%s,%s)=%d want %d", c.a, c.b, got, c.want)
		}
	}
}

func makeArchive(t *testing.T, bin []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	name := "assh_9.9.9_linux_amd64/assh"
	tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(bin))})
	tw.Write(bin)
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func TestCheckAndApply(t *testing.T) {
	newBin := bytes.Repeat([]byte("newkernel"), 200000) // > 1MiB
	archive := makeArchive(t, newBin)
	sum := sha256.Sum256(archive)
	sums := fmt.Sprintf("%s  assh_9.9.9_linux_amd64.tar.gz\n", hex.EncodeToString(sum[:]))

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/releases/latest"):
			fmt.Fprintf(w, `{"tag_name":"v9.9.9","name":"v9.9.9","body":"notes","assets":[
				{"name":"assh_9.9.9_linux_amd64.tar.gz","browser_download_url":"%s/dl/asset"},
				{"name":"SHA256SUMS.txt","browser_download_url":"%s/dl/sums"}]}`, srv.URL, srv.URL)
		case r.URL.Path == "/dl/asset":
			w.Write(archive)
		case r.URL.Path == "/dl/sums":
			w.Write([]byte(sums))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	chk := &Checker{APIBase: srv.URL, GOOS: "linux", GOARCH: "amd64"}
	st := chk.Check(context.Background(), "1.2.0")
	if !st.Available || st.Latest.Version != "9.9.9" {
		t.Fatalf("check: %+v", st)
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "assh")
	os.WriteFile(exe, []byte("old"), 0o755)
	if err := chk.Apply(context.Background(), st.Latest, exe); err != nil {
		t.Fatalf("apply: %v", err)
	}
	got, _ := os.ReadFile(exe)
	if !bytes.Equal(got, newBin) {
		t.Fatal("binary not replaced")
	}
	bak, _ := os.ReadFile(exe + ".bak")
	if string(bak) != "old" {
		t.Fatal("backup missing")
	}
	// tampered sums must refuse
	bad := *st.Latest
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "sums") {
			w.Write([]byte("0000  assh_9.9.9_linux_amd64.tar.gz\n"))
			return
		}
		w.Write(archive)
	}))
	defer srv2.Close()
	bad.AssetURL = srv2.URL + "/asset"
	bad.SumsURL = srv2.URL + "/sums"
	if err := chk.Apply(context.Background(), &bad, exe); err == nil {
		t.Fatal("tampered archive accepted")
	}
}
