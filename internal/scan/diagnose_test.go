package scan

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// diagnoseRunner answers the individual probes by command and flag.
type diagnoseRunner struct {
	scanimageList string
	lsusbOut      string
	findScanner   string
	dpkgOut       string
	dpkgStderr    string
	dpkgErr       error
}

func (r *diagnoseRunner) Run(_ context.Context, name string, args ...string) (string, string, error) {
	switch name {
	case "scanimage":
		if len(args) > 0 && args[0] == "--version" {
			return "scanimage (sane-backends) 1.2.1", "", nil
		}
		return r.scanimageList, "", nil
	case "lsusb":
		return r.lsusbOut, "", nil
	case "sane-find-scanner":
		return r.findScanner, "", nil
	case "dpkg-query":
		return r.dpkgOut, r.dpkgStderr, r.dpkgErr
	}
	return "", "", nil
}

func withSaneDir(t *testing.T, files map[string]string) {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	previous := saneConfigDir
	saneConfigDir = dir
	t.Cleanup(func() { saneConfigDir = previous })
}

func TestDiagnoseAdvisesBrscan4WhenBrotherDeviceIsVisible(t *testing.T) {
	withSaneDir(t, map[string]string{"dll.conf": "airscan\n"})
	svc := NewService(newStore(t), t.TempDir(), &diagnoseRunner{
		scanimageList: "No scanners were identified.",
		lsusbOut: `Bus 002 Device 001: ID 1d6b:0003 Linux Foundation 3.0 root hub
Bus 001 Device 004: ID 04f9:0248 Brother Industries, Ltd DCP-7060D`,
		dpkgOut: "sane-utils 1.2.1-2\nsane-airscan 0.99.27-1\n",
	})

	d := svc.Diagnose(context.Background())
	if !d.ScanImageOK {
		t.Fatal("scanimage should be reported as available")
	}
	if len(d.Scanners) != 0 {
		t.Fatalf("scanners = %+v, want none", d.Scanners)
	}
	if !strings.Contains(d.Advice, "brscan4") {
		t.Errorf("advice = %q, want it to mention brscan4", d.Advice)
	}
	if len(d.USBDevices) != 1 || !strings.Contains(d.USBDevices[0], "Brother") {
		t.Errorf("usb devices = %v, want only the Brother device", d.USBDevices)
	}
}

func TestDiagnoseAdviceMentionsOpenBackendWhenUsbIsEmpty(t *testing.T) {
	withSaneDir(t, map[string]string{"dll.conf": "airscan\n"})
	svc := NewService(newStore(t), t.TempDir(), &diagnoseRunner{
		lsusbOut: "Bus 002 Device 001: ID 1d6b:0003 Linux Foundation 3.0 root hub",
		dpkgOut:  "sane-utils 1.2.1-2\n",
	})

	d := svc.Diagnose(context.Background())
	if !strings.Contains(d.Advice, "/dev/bus/usb") {
		t.Errorf("advice = %q, want a USB mount hint", d.Advice)
	}
	if len(d.USBDevices) != 0 {
		t.Errorf("usb devices = %v, want none", d.USBDevices)
	}
}

func TestDiagnoseAdviceClearedWhenScannerIsFound(t *testing.T) {
	withSaneDir(t, map[string]string{"dll.conf": "brother4\n"})
	svc := NewService(newStore(t), t.TempDir(), &diagnoseRunner{
		scanimageList: "device `brother4:bus2;dev1' is a Brother DCP-7060D USB scanner",
		lsusbOut:      "Bus 001 Device 004: ID 04f9:0248 Brother Industries, Ltd DCP-7060D",
		dpkgOut:       "brscan4 0.4.11-1\n",
	})

	d := svc.Diagnose(context.Background())
	if d.Advice != "" {
		t.Errorf("advice = %q, want empty when a scanner responds", d.Advice)
	}
	if len(d.Scanners) != 1 || d.Scanners[0].URI != "brother4:bus2;dev1" {
		t.Fatalf("scanners = %+v, want the brother4 device", d.Scanners)
	}
}

func TestReadSaneBackendsSkipsCommentsAndDuplicates(t *testing.T) {
	withSaneDir(t, map[string]string{
		"dll.conf":              "# net\nairscan\nbrother4 # trailing\n\nbrother4\n",
		"dll.conf.d/extra.conf": "epson2\n# pixma\n",
	})
	backends := readSaneBackends(saneConfigDir)
	want := []string{"airscan", "brother4", "epson2"}
	if strings.Join(backends, ",") != strings.Join(want, ",") {
		t.Fatalf("backends = %v, want %v", backends, want)
	}
}

func TestParsePackageVersions(t *testing.T) {
	out := "sane-utils 1.2.1-2\nsane-airscan 0.99.27-1\n"
	got := parsePackageVersions(out)
	if got["sane-utils"] != "1.2.1-2" || got["sane-airscan"] != "0.99.27-1" {
		t.Fatalf("packages = %v", got)
	}
}

func TestDiagnoseKeepsPackagesWhenDpkgQueryPartiallyFails(t *testing.T) {
	withSaneDir(t, map[string]string{"dll.conf": "airscan\n"})
	svc := NewService(newStore(t), t.TempDir(), &diagnoseRunner{
		dpkgOut:    "sane-utils 1.2.1-2\n",
		dpkgStderr: "dpkg-query: no packages found matching brscan4",
		dpkgErr:    errors.New("exit status 1"),
	})

	d := svc.Diagnose(context.Background())
	if d.Packages["sane-utils"] != "1.2.1-2" {
		t.Fatalf("packages = %v, want the installed package kept when brscan4 is missing", d.Packages)
	}
}

func TestDiagnoseNeverReturnsNilCollections(t *testing.T) {
	withSaneDir(t, nil)
	svc := NewService(newStore(t), t.TempDir(), &diagnoseRunner{})

	d := svc.Diagnose(context.Background())
	if d.Scanners == nil || d.Backends == nil || d.USBDevices == nil || d.Packages == nil {
		t.Fatalf("collections must be non-nil so the JSON stays arrays/objects: %+v", d)
	}
}
