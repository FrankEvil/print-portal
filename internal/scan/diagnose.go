package scan

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/liuzhaojun/print-portal/internal/cups"
)

// Diagnosis explains why a scan cannot start. The scan page is the only place
// users look when "发现扫描仪" comes back empty, so instead of a bare
// "scanimage -L failed" it reports the SANE backends, the USB devices the
// container can see and which driver packages are missing.
type Diagnosis struct {
	ScanImageOK       bool              `json:"scanimage_ok"`
	ScanImageOutput   string            `json:"scanimage_output"`
	FindScannerOutput string            `json:"sane_find_scanner"`
	Backends          []string          `json:"backends"`
	USBDevices        []string          `json:"usb_devices"`
	Packages          map[string]string `json:"packages"`
	Scanners          []cups.Scanner    `json:"scanners"`
	Advice            string            `json:"advice"`
}

// saneConfigDir is a variable so tests can point it at a fixture directory.
var saneConfigDir = "/etc/sane.d"

// diagnosePackages are the SANE packages worth reporting. brscan4 is a closed
// source Brother backend that users install themselves through the driver page.
var diagnosePackages = []string{"sane-utils", "sane-airscan", "brscan4", "libusb-0.1-4"}

// Diagnose collects the scanner environment. Every probe is best-effort: a
// missing command or permission error becomes part of the report instead of an
// error, because the report exists to explain exactly that kind of failure.
func (s *Service) Diagnose(ctx context.Context) *Diagnosis {
	// Slices start non-nil so the JSON stays [] instead of null: the scan page
	// reads .length on them.
	d := &Diagnosis{
		Packages:   map[string]string{},
		Backends:   []string{},
		USBDevices: []string{},
		Scanners:   []cups.Scanner{},
	}

	if _, _, err := s.runner.Run(ctx, "scanimage", "--version"); err == nil {
		d.ScanImageOK = true
	}
	// Every probe keeps whatever output it produced, including the error path:
	// `scanimage -L` and `sane-find-scanner` report "no scanner" on stderr.
	listOut, listErr, _ := s.runner.Run(ctx, "scanimage", "-L")
	d.ScanImageOutput = joinOutput(listOut, listErr)
	d.Scanners = cups.ParseScannerLines(listOut)

	findOut, findErr, _ := s.runner.Run(ctx, "sane-find-scanner", "-q")
	d.FindScannerOutput = joinOutput(findOut, findErr)

	if out, _, _ := s.runner.Run(ctx, "lsusb"); strings.TrimSpace(out) != "" {
		d.USBDevices = parseUSBDevices(out)
	}

	// dpkg-query exits non-zero as soon as one queried package is missing, but
	// still prints the packages that are installed, so parse stdout regardless.
	args := append([]string{"-W", "-f=${Package} ${Version}\n"}, diagnosePackages...)
	if out, _, _ := s.runner.Run(ctx, "dpkg-query", args...); strings.TrimSpace(out) != "" {
		d.Packages = parsePackageVersions(out)
	}

	d.Backends = readSaneBackends(saneConfigDir)
	d.Advice = adviceFor(d)
	return d
}

// joinOutput merges stdout and stderr, skipping the empty half.
func joinOutput(out, stderr string) string {
	out = strings.TrimSpace(out)
	stderr = strings.TrimSpace(stderr)
	switch {
	case out == "":
		return stderr
	case stderr == "":
		return out
	default:
		return out + "\n" + stderr
	}
}

// parseUSBDevices keeps `lsusb` lines that are not root hubs.
func parseUSBDevices(out string) []string {
	devices := []string{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.Contains(line, "root hub") {
			continue
		}
		devices = append(devices, line)
	}
	return devices
}

// parsePackageVersions turns `dpkg-query -W` output into name -> version.
func parsePackageVersions(out string) map[string]string {
	packages := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 {
			continue
		}
		packages[fields[0]] = fields[1]
	}
	return packages
}

// readSaneBackends lists the enabled SANE backends (uncommented dll.conf
// entries plus drop-ins), which is what `scanimage -L` actually probes.
func readSaneBackends(dir string) []string {
	seen := map[string]bool{}
	// Kept non-nil so the JSON contract stays [] rather than null.
	backends := []string{}
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || strings.HasPrefix(name, "#") || seen[name] {
			return
		}
		seen[name] = true
		backends = append(backends, name)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "dll.conf")); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			add(strings.TrimSpace(strings.SplitN(line, "#", 2)[0]))
		}
	}
	entries, err := os.ReadDir(filepath.Join(dir, "dll.conf.d"))
	if err != nil {
		return backends
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".conf") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, "dll.conf.d", entry.Name()))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			add(strings.TrimSpace(strings.SplitN(line, "#", 2)[0]))
		}
	}
	return backends
}

// adviceFor turns the raw probe results into one actionable sentence.
func adviceFor(d *Diagnosis) string {
	if len(d.Scanners) > 0 {
		return ""
	}
	if !d.ScanImageOK {
		return "容器内没有可用的 scanimage 命令（sane-utils 未安装），请重新部署镜像。"
	}
	hasBrother := false
	for _, dev := range d.USBDevices {
		if strings.Contains(strings.ToLower(dev), "brother") || strings.Contains(strings.ToLower(dev), "scanner") {
			hasBrother = true
			break
		}
	}
	brscan4 := d.Packages["brscan4"]
	brotherBackend := false
	for _, b := range d.Backends {
		if b == "brother4" || b == "brother3" || b == "brother2" {
			brotherBackend = true
			break
		}
	}
	switch {
	case hasBrother && brscan4 == "":
		return "USB 总线上已经看到扫描设备，但容器内没有安装对应 SANE 后端。Brother 机型请在“管理 → 驱动”上传 brscan4 的 .deb 驱动包（Brother 官网下载，注意选择 amd64 / arm64 与本机一致）。"
	case brotherBackend && brscan4 == "":
		return "SANE 已启用 brother 后端，但 brscan4 驱动包未安装成功，请重新上传 brscan4 的 .deb 驱动包。"
	case len(d.USBDevices) == 0:
		return "容器看不到任何 USB 设备：请确认扫描仪已开机并插在 NAS 上、容器以 privileged 运行且挂载了 /dev/bus/usb。"
	default:
		return "SANE 后端已加载，但没有扫描仪响应。可尝试重新插拔 USB、确认 brscan4 驱动与设备架构一致，或改用网络扫描（sane-airscan 已内置）。"
	}
}
