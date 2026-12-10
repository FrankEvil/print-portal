package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liuzhaojun/print-portal/internal/config"
	"github.com/liuzhaojun/print-portal/internal/cups"
	"github.com/liuzhaojun/print-portal/internal/job"
	"github.com/liuzhaojun/print-portal/internal/scan"
	"github.com/liuzhaojun/print-portal/internal/storage"
)

const syntheticKey = "unit-test-key-not-a-production-secret"

// No listener is opened and no CUPS or printer command is executed.
func dualFixture(t *testing.T) (*Server, string) {
	t.Helper()
	dir := t.TempDir()
	nas := t.TempDir()
	store, err := storage.Open(filepath.Join(dir, "jobs.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	in := config.Config{AuthMode: "fnos", Addr: "127.0.0.1:8088", DirectEnabled: true, FnOSPrefix: "/app/print-portal", DataDir: dir, StaticDir: t.TempDir(), NASRoots: nas, AdminToken: syntheticKey, MaxUploadMB: 10, DirectPublicURL: "https://print.example.test"}
	if err := os.WriteFile(filepath.Join(in.StaticDir, "index.html"), []byte(`<html><head><base href="/"></head><body>test</body></html>`), 0600); err != nil {
		t.Fatal(err)
	}
	cc := cups.NewClient(testRunner{}, "")
	l := log.New(io.Discard, "", 0)
	s := New(in, store, cc, job.New(store, cc, testConverter{}, dir, l), nil, nil, nil, scan.NewService(store, dir, testRunner{}), l)
	if err := store.CreatePrinter(&storage.Printer{Name: "fake", PPDQueue: "sample-ppd", RAWQueue: "sample-raw", DeviceURI: "file:test", IsDefault: true}); err != nil {
		t.Fatal(err)
	}
	return s, nas
}

func call(t *testing.T, h http.Handler, req *http.Request, uid string, admin bool, token string, status int) *httptest.ResponseRecorder {
	t.Helper()
	if uid != "" {
		req.Header.Set("X-Trim-Userid", uid)
	}
	if admin {
		req.Header.Set("X-Trim-Isadmin", "true")
	}
	if token != "" {
		req.Header.Set("X-Admin-Token", token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != status {
		t.Fatalf("%s %s status=%d want=%d: %s", req.Method, req.URL.Path, w.Code, status, w.Body.String())
	}
	return w
}

func TestEntryAuthMatrixAndSharedBootstrap(t *testing.T) {
	s, _ := dualFixture(t)
	g, d := s.SocketHandler(), s.Handler()
	get := func(path string) *http.Request { return httptest.NewRequest("GET", path, nil) }
	for _, x := range []struct {
		name             string
		h                http.Handler
		path, mode, base string
		picker           bool
	}{
		{"gateway", g, "/app/print-portal/api/auth/config", "fnos", "/app/print-portal/", true},
		{"direct", d, "/api/auth/config", "token", "/", false},
	} {
		r := call(t, x.h, get(x.path), "", false, "", 200)
		var conf struct {
			Mode         string
			BasePath     string `json:"base_path"`
			Capabilities struct {
				Picker bool `json:"nas_picker"`
			}
			Login bool `json:"token_login"`
			Auth  bool `json:"auth_required"`
		}
		if err := json.Unmarshal(r.Body.Bytes(), &conf); err != nil {
			t.Fatal(err)
		}
		if conf.Mode != x.mode || conf.BasePath != x.base || conf.Capabilities.Picker != x.picker || !conf.Auth || conf.Login == x.picker {
			t.Fatalf("%s: %+v", x.name, conf)
		}
	}
	admin := "/api/admin/sharing"
	call(t, d, get(admin), "", false, "", 401)
	call(t, d, get(admin), "1", true, "", 401)
	call(t, g, get(admin), "", false, syntheticKey, 401)
	call(t, g, get(admin), "user", false, "", 403)
	for _, x := range []struct {
		h              http.Handler
		uid, key, mode string
	}{{g, "admin", "", "fnos"}, {d, "", syntheticKey, "token"}} {
		resp := call(t, x.h, get(admin), x.uid, true, x.key, 200)
		var sh struct {
			Mode       string `json:"auth_mode"`
			DeployMode string `json:"deploy_mode"`
			URL        string `json:"direct_web_url"`
		}
		if err := json.Unmarshal(resp.Body.Bytes(), &sh); err != nil || sh.Mode != x.mode || sh.DeployMode != "fnos" || sh.URL != "https://print.example.test/" {
			t.Fatalf("sharing %s", resp.Body.String())
		}
	}
	login := func(key string) *http.Request {
		return httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(fmt.Sprintf(`{"token":%q}`, key)))
	}
	call(t, d, login(syntheticKey), "", false, "", 200)
	call(t, d, login("wrong"), "", false, "", 401)
	call(t, g, login(syntheticKey), "admin", true, "", 400)
	r := call(t, g, get("/app/print-portal/admin/printers"), "1", true, "", 200)
	if strings.Count(r.Body.String(), "<base ") != 1 || !strings.Contains(r.Body.String(), `href="/app/print-portal/"`) {
		t.Errorf("gateway HTML: %s", r.Body.String())
	}
	r = call(t, d, get("/scan"), "", false, "", 200)
	if strings.Count(r.Body.String(), "<base ") != 1 || !strings.Contains(r.Body.String(), `href="/"`) {
		t.Errorf("direct HTML: %s", r.Body.String())
	}
	call(t, d, get("/assets/missing.js"), "", false, "", 404)
	s.cfg.DirectEnabled = false
	call(t, s.Handler(), get(admin), "admin", true, syntheticKey, 401)
	call(t, s.Handler(), get("/healthz"), "", false, "", 200)
	call(t, s.SocketHandler(), get(admin), "admin", true, "", 200)
	s.cfg.DirectEnabled = true
	s.cfg.AdminToken = ""
	call(t, s.Handler(), get(admin), "1", true, "", 401)
	call(t, s.SocketHandler(), get(admin), "admin", true, "", 200)
}

func TestJobFileAllowsMaintenanceSource(t *testing.T) {
	s, _ := dualFixture(t)
	maint := &storage.Job{PrinterID: 1, Source: "maintenance", Filename: "防堵维护页.pdf", Status: "completed"}
	if err := s.store.CreateJob(maint); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(s.cfg.DataDir, "jobs", fmt.Sprintf("%d", maint.ID))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "converted.pdf"), []byte("%PDF-1.4\n%%EOF\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	local := &storage.Job{PrinterID: 1, Source: "local", Filename: "local.pdf", Status: "completed"}
	if err := s.store.CreateJob(local); err != nil {
		t.Fatal(err)
	}
	call(t, s.Handler(), httptest.NewRequest("GET", fmt.Sprintf("/api/jobs/%d/file", maint.ID), nil), "", false, syntheticKey, 200)
	call(t, s.Handler(), httptest.NewRequest("GET", fmt.Sprintf("/api/jobs/%d/file", local.ID), nil), "", false, syntheticKey, 404)
}

func formReq(t *testing.T, path string, fields map[string]string, filename string, data []byte) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if filename != "" {
		f, e := w.CreateFormFile("file", filename)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = f.Write(data); e != nil {
			t.Fatal(e)
		}
	}
	if e := w.Close(); e != nil {
		t.Fatal(e)
	}
	r := httptest.NewRequest("POST", path, &buf)
	r.Header.Set("Content-Type", w.FormDataContentType())
	return r
}

func TestDualIngressFilesPreviewsAndOneQueue(t *testing.T) {
	s, nas := dualFixture(t)
	g, d := s.SocketHandler(), s.Handler()
	pdf := []byte("%PDF-1.4\nunit-test\n%%EOF\n")
	path := filepath.Join(nas, "doc.pdf")
	if err := os.WriteFile(path, pdf, 0600); err != nil {
		t.Fatal(err)
	}
	pathJSON, _ := json.Marshal(map[string]any{"nas_path": path})
	jsonReq := func(path string, b []byte) *http.Request {
		return httptest.NewRequest("POST", path, bytes.NewReader(b))
	}
	create := func(w *httptest.ResponseRecorder) string {
		var out struct {
			ID string `json:"preview_id"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.ID == "" {
			t.Fatalf("no preview: %s", w.Body.String())
		}
		return out.ID
	}
	nasID := create(call(t, g, jsonReq("/api/preview/session-from-nas", pathJSON), "100", false, "", 200))
	call(t, d, jsonReq("/api/preview/session-from-nas", pathJSON), "", false, syntheticKey, 403)
	for _, x := range []struct {
		path   string
		fields map[string]string
	}{
		{"/api/preview", map[string]string{"nas_path": path}},
		{"/api/printmode/booklet", map[string]string{"nas_path": path}},
		{"/api/printmode/longimage", map[string]string{"nas_path": path}},
		{"/api/printmode/invoice", map[string]string{"item_sources": `["nas"]`, "nas_paths": fmt.Sprintf("[%q]", path)}},
		{"/api/printmode/photos", map[string]string{"item_sources": `["nas"]`, "nas_paths": fmt.Sprintf("[%q]", path)}},
		{"/api/printmode/photos/manual", map[string]string{"item_sources": `["nas"]`, "nas_paths": fmt.Sprintf("[%q]", path), "layout": `{}`}},
	} {
		call(t, d, formReq(t, x.path, x.fields, "", nil), "", false, syntheticKey, 403)
	}
	call(t, d, httptest.NewRequest("GET", "/api/nas/preview", nil), "", false, syntheticKey, 403)
	call(t, d, jsonReq("/api/print/nas", []byte("{}")), "", false, syntheticKey, 403)
	id := create(call(t, d, formReq(t, "/api/preview/session", nil, "sample.pdf", pdf), "", false, syntheticKey, 200))
	prev := func(id string) *http.Request { return httptest.NewRequest("GET", "/api/printmode/preview/"+id, nil) }
	call(t, g, prev(nasID), "200", false, "", 404)
	call(t, d, prev(nasID), "", false, syntheticKey, 404)
	call(t, g, prev(id), "100", false, "", 404)
	r := prev(id)
	r.Header.Set("Range", "bytes=0-3")
	w := call(t, d, r, "", false, syntheticKey, 206)
	if w.Body.String() != "%PDF" || w.Header().Get("Content-Range") == "" {
		t.Fatal("authenticated PDF range failed")
	}
	job := func(id string) *http.Request {
		return formReq(t, "/api/print", map[string]string{"printer_id": "1", "preview_id": id}, "", nil)
	}
	call(t, d, job(nasID), "", false, syntheticKey, 404)
	call(t, g, job(nasID), "100", false, "", 202)
	call(t, d, job(id), "", false, syntheticKey, 202)
	jobs, err := s.store.ListJobs(storage.JobFilter{Limit: 10})
	if err != nil || len(jobs) != 2 {
		t.Fatalf("expected two jobs in the same store: %d %v", len(jobs), err)
	}
	for _, j := range jobs {
		b, e := os.ReadFile(j.StoredPath)
		if e != nil || !bytes.Equal(b, pdf) {
			t.Fatal("wrong queued input", e)
		}
	}
}

func TestNASPrivateDirectoryExcluded(t *testing.T) {
	s, nas := dualFixture(t)
	priv := filepath.Join(nas, "private")
	if err := os.Mkdir(priv, 0700); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(priv, "pending.pdf")
	if err := os.WriteFile(f, []byte("%PDF-1.4"), 0600); err != nil {
		t.Fatal(err)
	}
	s.cfg.DirectConfigDir = priv
	payload, _ := json.Marshal(map[string]string{"nas_path": f})
	call(t, s.SocketHandler(), httptest.NewRequest("POST", "/api/preview/session-from-nas", bytes.NewReader(payload)), "100", false, "", 403)
}

// Exercise the two production handler entry points over their respective
// transports, including a local HTTPS reverse proxy. The proxy and upstreams
// are ephemeral test servers, not host/NAS configuration.
func TestBothWebTransportsWithProxyAndScanDownload(t *testing.T) {
	s, _ := dualFixture(t)
	direct := httptest.NewServer(s.Handler())
	defer direct.Close()
	target, err := url.Parse(direct.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httptest.NewTLSServer(httputil.NewSingleHostReverseProxy(target))
	defer proxy.Close()
	dir, err := os.MkdirTemp("/tmp", "pp-sock-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "app.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	gw := &http.Server{Handler: s.SocketHandler(), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = gw.Serve(ln) }()
	defer gw.Close()
	rt := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	defer rt.CloseIdleConnections()
	gwClient := &http.Client{Transport: rt, Timeout: 5 * time.Second}
	exchange := func(client *http.Client, req *http.Request, status int) ([]byte, http.Header) {
		t.Helper()
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != status {
			t.Fatalf("%s %s: status %d, err %v", req.Method, req.URL.Path, res.StatusCode, err)
		}
		return b, res.Header
	}
	gReq, _ := http.NewRequest("GET", "http://app.local/app/print-portal/api/auth/config", nil)
	c, _ := exchange(gwClient, gReq, 200)
	if !bytes.Contains(c, []byte(`"mode":"fnos"`)) {
		t.Fatalf("socket config %s", c)
	}
	// A large synthetic PDF transferred through our fixture proxy; no CLI,
	// hardware, fnOS/NGINX defaults or Internet connectivity are assumed.
	big := append([]byte("%PDF-1.4\n"), bytes.Repeat([]byte(" "), (1<<20)+128)...)
	big = append(big, []byte("\n%%EOF\n")...)
	form := formReq(t, "/api/preview/session", nil, "size.pdf", big)
	outReq, _ := http.NewRequest("POST", proxy.URL+"/api/preview/session", form.Body)
	outReq.Header.Set("Content-Type", form.Header.Get("Content-Type"))
	outReq.Header.Set("X-Admin-Token", syntheticKey)
	c, _ = exchange(proxy.Client(), outReq, 200)
	var preview struct {
		ID string `json:"preview_id"`
	}
	if err := json.Unmarshal(c, &preview); err != nil || preview.ID == "" {
		t.Fatalf("bad response: %s", c)
	}
	req, _ := http.NewRequest("GET", proxy.URL+"/api/printmode/preview/"+preview.ID, nil)
	req.Header.Set("X-Admin-Token", syntheticKey)
	req.Header.Set("Range", "bytes=0-3")
	c, h := exchange(proxy.Client(), req, 206)
	if string(c) != "%PDF" || h.Get("Content-Range") != fmt.Sprintf("bytes 0-3/%d", len(big)) {
		t.Fatal("proxy lost PDF range")
	}
	scanPath := filepath.Join(s.cfg.DataDir, "scan.pdf")
	if err := os.WriteFile(scanPath, big[:16], 0600); err != nil {
		t.Fatal(err)
	}
	record := &storage.ScanJob{Scanner: "fixture", Filename: "scan.pdf", Format: "pdf", Status: "completed", StoredPath: scanPath}
	if err := s.store.CreateScanJob(record); err != nil {
		t.Fatal(err)
	}
	req, _ = http.NewRequest("GET", fmt.Sprintf("%s/api/scans/%d/download", proxy.URL, record.ID), nil)
	exchange(proxy.Client(), req, 401)
	req.Header.Set("X-Admin-Token", syntheticKey)
	c, h = exchange(proxy.Client(), req, 200)
	if !bytes.Equal(c, big[:16]) || !strings.Contains(h.Get("Content-Disposition"), "scan.pdf") {
		t.Fatal("scan download was not delivered")
	}
}
