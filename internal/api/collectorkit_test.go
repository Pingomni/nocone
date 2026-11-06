package api

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Pingomni/nocone/internal/collector"
	"github.com/Pingomni/nocone/internal/secret"
)

// unpack lists a downloaded package's files and their contents, leaving out the large program.
func unpack(t *testing.T, body io.Reader) map[string]string {
	t.Helper()
	zr, err := gzip.NewReader(body)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return files
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		if int64(len(data)) != h.Size {
			t.Fatalf("%s: %d of %d bytes", h.Name, len(data), h.Size)
		}
		if strings.HasSuffix(h.Name, "/nocone") {
			if h.Mode&0o111 == 0 || len(data) < 1000 {
				t.Fatalf("program: mode %o, %d bytes", h.Mode, len(data))
			}
			data = nil
		}
		files[h.Name] = string(data)
	}
}

func TestCollectorDownload(t *testing.T) {
	srv := testServerWith(t, func(s *Server, p *pgxpool.Pool) {
		box, err := secret.New(make([]byte, 32))
		if err != nil {
			t.Fatal(err)
		}
		s.UseCollectors(collector.NewStore(p, box, nil))
	})
	base := srv.URL + "/api/v1"
	admin := signIn(t, srv.URL, "admin", "correct horse battery")

	// Signed out, there's nothing to download.
	if res := get(t, base+"/collectors/download"); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("signed out: %d", res.StatusCode)
	}
	res := get(t, base+"/collectors/download", admin)
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.Contains(res.Header.Get("Content-Disposition"), "nocone-collector-") {
		t.Fatalf("download: %d %v", res.StatusCode, res.Header)
	}
	files := unpack(t, res.Body)
	for _, name := range []string{"nocone-collector/nocone", "nocone-collector/install.sh", "nocone-collector/nocone-collector.service", "nocone-collector/README.txt"} {
		if _, ok := files[name]; !ok {
			t.Fatalf("missing %s in %v", name, files)
		}
	}
	installer := files["nocone-collector/install.sh"]
	if !strings.Contains(installer, `SERVER="http://127.0.0.1:`) || !strings.Contains(installer, `printf 'NOCONE_SERVER_URL=%s\nNOCONE_COLLECTOR_TOKEN=%s\n'`) || strings.Contains(installer, "%!") {
		t.Fatalf("installer:\n%s", installer)
	}
	if !strings.Contains(files["nocone-collector/nocone-collector.service"], "ExecStart=/usr/local/bin/nocone collector") {
		t.Fatal("service file")
	}

	// A collector's own token fetches it too, for installing from the command line, and a wrong one doesn't.
	status, body := call(t, http.MethodPost, base+"/collectors", `{"name":"kit","site":"branch"}`, admin)
	if status != http.StatusCreated {
		t.Fatalf("add collector: %d %s", status, body)
	}
	var created struct{ Token string }
	if err := json.Unmarshal([]byte(body), &created); err != nil {
		t.Fatal(err)
	}
	fetch := func(token string) *http.Response {
		req, _ := http.NewRequest(http.MethodGet, base+"/collector/download", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if res := fetch("nocol_wrong"); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d", res.StatusCode)
	}
	res = fetch(created.Token)
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("with token: %d", res.StatusCode)
	}
	if files := unpack(t, res.Body); len(files) != 4 {
		t.Fatalf("with token: %v", files)
	}
}
