package maintenance

import (
	"bytes"
	"context"
	"io"
	"log"
	"path/filepath"
	"testing"
	"time"

	"github.com/liuzhaojun/print-portal/internal/cups"
	"github.com/liuzhaojun/print-portal/internal/storage"
)

type stubRunner struct {
	state string
}

func (r stubRunner) Run(_ context.Context, name string, args ...string) (string, string, error) {
	if name == "lpstat" {
		if r.state == "stopped" {
			return "printer ink-ppd disabled since now -\n\tPaused\n", "", nil
		}
		return "printer ink-ppd is idle.  enabled since now\n", "", nil
	}
	return "", "", nil
}

func TestParseAndInWindow(t *testing.T) {
	if _, _, err := ParseWindow("09:00-21:00"); err != nil {
		t.Fatalf("valid window rejected: %v", err)
	}
	if _, _, err := ParseWindow("25:00-26:00"); err == nil {
		t.Fatal("invalid hour accepted")
	}
	t1 := time.Date(2026, 12, 8, 10, 30, 0, 0, time.Local)
	if !InWindow(t1, "09:00-21:00") {
		t.Error("10:30 should be in 09:00-21:00")
	}
	t2 := time.Date(2026, 12, 8, 2, 15, 0, 0, time.Local)
	if InWindow(t2, "09:00-21:00") {
		t.Error("02:15 should not be in 09:00-21:00")
	}
}

func TestGenerateAntiClogPDFHasCMYK(t *testing.T) {
	data := GenerateAntiClogPDF("Epson L3251", time.Date(2026, 12, 8, 10, 0, 0, 0, time.Local))
	if !bytes.HasPrefix(data, []byte("%PDF-1.4")) {
		t.Fatal("missing PDF header")
	}
	for _, token := range []string{"1 0 0 0 k", "0 1 0 0 k", "0 0 1 0 k", "0 0 0 1 k"} {
		if !bytes.Contains(data, []byte(token)) {
			t.Errorf("missing CMYK channel %q", token)
		}
	}
}

func TestAntiClogSchedulerIdleCheck(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(); err != nil {
		t.Fatal(err)
	}
	p := &storage.Printer{Name: "Ink", PPDQueue: "ink-ppd", RAWQueue: "ink-raw", DeviceURI: "usb://epson", IsDefault: true}
	if err := store.CreatePrinter(p); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdatePrinterAntiClog(p.ID, true, 3, "09:00-21:00"); err != nil {
		t.Fatal(err)
	}

	baseTime := time.Now()
	sched := NewAntiClog(store, cups.NewClient(stubRunner{state: "idle"}, ""), nil, dir, log.New(io.Discard, "", 0))

	// 1. 刚开启未满 3 天，不应触发
	sched.nowFn = func() time.Time { return baseTime.Add(24 * time.Hour) }
	if n := sched.CheckOnce(context.Background()); n != 0 {
		t.Fatalf("triggered too early: %d", n)
	}

	// 2. 超过 3 天但在凌晨窗口外，不应触发
	outside := time.Date(baseTime.Year(), baseTime.Month(), baseTime.Day()+4, 3, 0, 0, 0, time.Local)
	sched.nowFn = func() time.Time { return outside }
	if n := sched.CheckOnce(context.Background()); n != 0 {
		t.Fatalf("triggered outside window: %d", n)
	}

	// 3. 超过 3 天且在 09:00-21:00 窗口内，应触发 1 次维护任务
	inside := time.Date(baseTime.Year(), baseTime.Month(), baseTime.Day()+4, 11, 0, 0, 0, time.Local)
	sched.nowFn = func() time.Time { return inside }
	if n := sched.CheckOnce(context.Background()); n != 1 {
		t.Fatalf("triggered = %d, want 1", n)
	}

	// 4. 同一天再次巡检，因已记录 anti_clog_last_at，不应重复触发
	sched.nowFn = func() time.Time { return inside.Add(time.Hour) }
	if n := sched.CheckOnce(context.Background()); n != 0 {
		t.Fatalf("duplicate trigger = %d, want 0", n)
	}
}
