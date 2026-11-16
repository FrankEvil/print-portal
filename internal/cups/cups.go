package cups

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/liuzhaojun/print-portal/internal/layout"
)

// Runner abstracts external command execution, so the CUPS layer is testable.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (stdout, stderr string, err error)
}

// FileOutputRunner allows command stdout to be written directly to a file,
// avoiding buffering massive raster streams in Go memory.
type FileOutputRunner interface {
	RunToFile(ctx context.Context, dstPath string, name string, args ...string) (stderr string, err error)
}

// ExecRunner runs real commands.
type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, name string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	// Force a stable English locale so command output parsing is predictable
	// on localized hosts (macOS with zh_CN, NAS systems, ...).
	cmd.Env = append(os.Environ(), "LC_ALL=C", "LANG=C")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func (ExecRunner) RunToFile(ctx context.Context, dstPath string, name string, args ...string) (string, error) {
	out, err := os.Create(dstPath)
	if err != nil {
		return "", err
	}
	defer out.Close()

	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C", "LANG=C")
	cmd.Stdout = out
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err = cmd.Run()
	return stderr.String(), err
}

// Client is a thin wrapper around the CUPS command line tools.
type Client struct {
	runner Runner
	server string
}

func NewClient(runner Runner, server string) *Client {
	return &Client{runner: runner, server: server}
}

func (c *Client) command(ctx context.Context, name string, args ...string) (string, string, error) {
	if c.server != "" {
		args = append([]string{"-h", c.server}, args...)
	}
	return c.runner.Run(ctx, name, args...)
}

func (c *Client) Version(ctx context.Context) (string, error) {
	if out, _, err := c.runner.Run(ctx, "cups-config", "--version"); err == nil && strings.TrimSpace(out) != "" {
		return strings.TrimSpace(out), nil
	}
	// cups-config is part of the -dev package; fall back to the dpkg version.
	if out, _, err := c.runner.Run(ctx, "dpkg-query", "-W", "-f=${Version}", "cups"); err == nil && strings.TrimSpace(out) != "" {
		return strings.TrimSpace(out), nil
	}
	return "", fmt.Errorf("cannot determine CUPS version")
}

func (c *Client) SchedulerRunning(ctx context.Context) (bool, error) {
	out, _, err := c.command(ctx, "lpstat", "-r")
	if err != nil {
		return false, err
	}
	lower := strings.ToLower(out)
	if strings.Contains(lower, "not running") || strings.Contains(out, "未运行") {
		return false, nil
	}
	return strings.Contains(lower, "running") || strings.Contains(out, "正在运行"), nil
}

// PrinterStatus is the runtime state of one CUPS queue.
type PrinterStatus struct {
	Name         string   `json:"name"`
	State        string   `json:"state"` // idle / printing / stopped
	StateReasons []string `json:"state_reasons"`
	DeviceURI    string   `json:"device_uri"`
	MakeModel    string   `json:"make_model"`
	PrintingJob  string   `json:"printing_job,omitempty"`
	Accepting    bool     `json:"accepting"`
}

var printerLineRE = regexp.MustCompile(`^printer\s+(\S+)\s+(.*)$`)

// parsePrinterStatuses parses `lpstat -p` output, including localized
// Chinese output emitted by macOS CUPS even when LC_ALL=C is set.
func parsePrinterStatuses(out string) map[string]*PrinterStatus {
	result := map[string]*PrinterStatus{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if st := parseChinesePrinterLine(line); st != nil {
			result[st.Name] = st
			continue
		}
		m := printerLineRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		name := m[1]
		raw := strings.TrimSpace(m[2])
		rest := strings.ToLower(raw)
		rest = strings.TrimPrefix(rest, "is ")
		st := &PrinterStatus{Name: name, State: "stopped"}
		switch {
		case strings.HasPrefix(rest, "idle"):
			st.State = "idle"
		case strings.HasPrefix(rest, "printing"):
			st.State = "printing"
			lowerRaw := strings.ToLower(raw)
			if idx := strings.Index(lowerRaw, "printing "); idx >= 0 {
				job := raw[idx+len("printing "):]
				job = strings.TrimSpace(strings.SplitN(job, ".", 2)[0])
				if job != "" {
					st.PrintingJob = job
				}
			}
		case strings.HasPrefix(rest, "disabled") || strings.HasPrefix(rest, "stopped"):
			st.State = "stopped"
		}
		if strings.Contains(rest, "disabled since") || strings.Contains(rest, "stopped") {
			st.State = "stopped"
		}
		result[name] = st
	}
	return result
}

// parseChinesePrinterLine handles lines like:
// 打印机canon-ir-adv-c5560-ppd闲置，启用时间始于...
// 打印机queue正在打印queue-123，...
func parseChinesePrinterLine(line string) *PrinterStatus {
	const prefix = "打印机"
	if !strings.HasPrefix(line, prefix) {
		return nil
	}
	rest := strings.TrimPrefix(line, prefix)
	states := []struct {
		word  string
		state string
	}{
		{"正在打印", "printing"},
		{"闲置", "idle"},
		{"已停用", "stopped"},
		{"已禁用", "stopped"},
		{"停止", "stopped"},
	}
	for _, s := range states {
		idx := strings.Index(rest, s.word)
		if idx <= 0 {
			continue
		}
		st := &PrinterStatus{Name: strings.TrimSpace(rest[:idx]), State: s.state}
		if s.word == "正在打印" {
			job := rest[idx+len(s.word):]
			if cut := strings.IndexAny(job, "，。"); cut >= 0 {
				job = job[:cut]
			}
			st.PrintingJob = strings.TrimSpace(job)
		}
		return st
	}
	return nil
}

// parseDeviceURIs parses `lpstat -v` output (English and Chinese variants).
func parseDeviceURIs(out string) map[string]string {
	result := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "用于") && strings.Contains(line, "的设备") {
			rest := strings.TrimPrefix(line, "用于")
			idx := strings.Index(rest, "的设备")
			name := strings.TrimSpace(rest[:idx])
			uri := strings.TrimSpace(rest[idx+len("的设备"):])
			uri = strings.TrimPrefix(uri, "：")
			uri = strings.TrimPrefix(uri, ":")
			if name != "" {
				result[name] = strings.TrimSpace(uri)
			}
			continue
		}
		if !strings.HasPrefix(line, "device for ") {
			continue
		}
		rest := strings.TrimPrefix(line, "device for ")
		parts := strings.SplitN(rest, ": ", 2)
		if len(parts) == 2 {
			result[strings.TrimSpace(parts[0])] = strings.TrimSpace(parts[1])
		}
	}
	return result
}

// parseAccepting parses `lpstat -a` output (English and Chinese).
func parseAccepting(out string) map[string]bool {
	result := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.Contains(line, "正在接受请求") {
			name := strings.TrimSpace(strings.SplitN(line, "正在接受请求", 2)[0])
			if name != "" {
				result[name] = true
			}
			continue
		}
		if strings.Contains(line, "不接受请求") || strings.Contains(line, "拒绝请求") {
			name := strings.TrimSpace(strings.SplitN(line, "不接受请求", 2)[0])
			result[name] = false
			continue
		}
		if strings.HasPrefix(line, "printer ") {
			rest := strings.TrimPrefix(line, "printer ")
			accepting := strings.Contains(rest, "accepting requests") && !strings.Contains(rest, "not accepting requests")
			name := strings.Fields(rest)[0]
			result[name] = accepting
			continue
		}
		// Linux lpstat -a omits the "printer " prefix:
		// "brother-ppd accepting requests since ..."
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			rest := strings.ToLower(line)
			if strings.Contains(rest, "not accepting requests") {
				result[fields[0]] = false
			} else if strings.Contains(rest, "accepting requests") {
				result[fields[0]] = true
			}
		}
	}
	return result
}

func (c *Client) ListPrinters(ctx context.Context) ([]PrinterStatus, error) {
	pOut, _, err := c.command(ctx, "lpstat", "-p")
	if err != nil && pOut == "" {
		return nil, err
	}
	vOut, _, _ := c.command(ctx, "lpstat", "-v")
	aOut, _, _ := c.command(ctx, "lpstat", "-a")
	statuses := parsePrinterStatuses(pOut)
	uris := parseDeviceURIs(vOut)
	accepting := parseAccepting(aOut)
	out := make([]PrinterStatus, 0, len(statuses))
	for name, st := range statuses {
		st.DeviceURI = uris[name]
		st.Accepting = accepting[name]
		out = append(out, *st)
	}
	return out, nil
}

// Job is a task as reported by CUPS.
type Job struct {
	ID      string `json:"id"`
	Queue   string `json:"queue"`
	User    string `json:"user"`
	Size    int64  `json:"size"`
	State   string `json:"state"`
	Name    string `json:"name"`
	Created string `json:"created"`
}

var jobLineRE = regexp.MustCompile(`^(\S+?)-(\d+)\s+(\S+)\s+(\d+)\s+(.*)$`)

// parseJobLines parses `lpstat -o` style output.
func parseJobLines(out string) []Job {
	var jobs []Job
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		m := jobLineRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		size, _ := strconv.ParseInt(m[4], 10, 64)
		jobs = append(jobs, Job{
			ID:      m[1] + "-" + m[2],
			Queue:   m[1],
			User:    m[3],
			Size:    size,
			Created: strings.TrimSpace(m[5]),
		})
	}
	return jobs
}

// ListActiveJobs returns jobs CUPS still considers active.
func (c *Client) ListActiveJobs(ctx context.Context) ([]Job, error) {
	out, _, err := c.command(ctx, "lpstat", "-W", "not-completed", "-o")
	if err != nil {
		return nil, err
	}
	jobs := parseJobLines(out)
	for i := range jobs {
		jobs[i].State = "active"
	}
	return jobs, nil
}

// ListCompletedJobs returns jobs CUPS considers successfully completed.
func (c *Client) ListCompletedJobs(ctx context.Context) ([]Job, error) {
	out, _, err := c.command(ctx, "lpstat", "-W", "completed", "-o")
	if err != nil {
		return nil, err
	}
	jobs := parseJobLines(out)
	for i := range jobs {
		jobs[i].State = "completed"
	}
	return jobs, nil
}

// ListAllJobs returns jobs including completed history.
func (c *Client) ListAllJobs(ctx context.Context) ([]Job, error) {
	out, _, err := c.command(ctx, "lpstat", "-W", "all", "-o")
	if err != nil {
		return nil, err
	}
	return parseJobLines(out), nil
}

// parseRequestID extracts the job id from `lp` output (English or Chinese).
func parseRequestID(out string) string {
	re := regexp.MustCompile(`(?:request id is|请求id是)\s*([^\s（(]+)`)
	m := re.FindStringSubmatch(out)
	if m == nil {
		return ""
	}
	return strings.TrimSpace(m[1])
}

// PrintOptions are the webpage printing parameters.
type PrintOptions struct {
	PageRange    string
	Duplex       string
	Copies       int
	PaperSize    string
	Orientation  string
	ColorMode    string
	Scaling      string
	ExtraOptions map[string]string
	Layout       layout.Options
	// IPPUser is sent as the job's requesting-user-name. macOS shared printers
	// enforce an ACL on this attribute; leaving it empty uses the CUPS default
	// (root), which those printers reject with "Not allowed to print".
	IPPUser string
	// LaidOut reports that the PDF was produced by layout.Apply, so its page
	// geometry already matches the target paper. Passing orientation or scaling
	// to CUPS in that case would rotate or resize the content a second time.
	LaidOut bool
}

// Submit sends a file to a CUPS queue and returns the CUPS job id.
func (c *Client) Submit(ctx context.Context, queue, file string, opts PrintOptions) (string, error) {
	args := []string{"-d", queue}
	if user := strings.TrimSpace(opts.IPPUser); user != "" {
		args = append(args, "-U", user)
	}
	if opts.PageRange != "" {
		args = append(args, "-o", "page-ranges="+opts.PageRange)
	}
	switch opts.Duplex {
	case "two-sided-long-edge", "two-sided-short-edge":
		args = append(args, "-o", "sides="+opts.Duplex)
	default:
		args = append(args, "-o", "sides=one-sided")
	}
	if opts.PaperSize != "" {
		args = append(args, "-o", "media="+opts.PaperSize)
	}
	if !opts.LaidOut && opts.Orientation == "landscape" {
		args = append(args, "-o", "orientation-requested=4")
	}
	switch opts.ColorMode {
	case "monochrome":
		args = append(args, "-o", "print-color-mode=monochrome")
	case "color":
		args = append(args, "-o", "print-color-mode=color")
	}
	if !opts.LaidOut {
		switch opts.Scaling {
		case "fit", "auto":
			args = append(args, "-o", "fit-to-page")
		case "fill":
			args = append(args, "-o", "fill")
		}
	}
	copies := opts.Copies
	if copies <= 0 {
		copies = 1
	}
	args = append(args, "-n", strconv.Itoa(copies), file)
	out, stderr, err := c.command(ctx, "lp", args...)
	if err != nil {
		return "", fmt.Errorf("lp failed: %s: %w", strings.TrimSpace(stderr), err)
	}
	id := parseRequestID(out)
	if id == "" {
		return "", fmt.Errorf("could not parse lp output: %s", strings.TrimSpace(out))
	}
	return id, nil
}

var ErrNoPPD = errors.New("PPD not found")

// PrintOptionArgsForTest exposes the option list so other packages can assert
// which flags reach CUPS.
func PrintOptionArgsForTest(opts PrintOptions) []string {
	return printOptionArgs(opts)
}

func printOptionArgs(opts PrintOptions) []string {
	var out []string
	if opts.PageRange != "" {
		out = append(out, "page-ranges="+opts.PageRange)
	}
	switch opts.Duplex {
	case "two-sided-long-edge", "two-sided-short-edge":
		out = append(out, "sides="+opts.Duplex)
	default:
		out = append(out, "sides=one-sided")
	}
	if opts.PaperSize != "" {
		out = append(out, "media="+opts.PaperSize)
	}
	if !opts.LaidOut && opts.Orientation == "landscape" {
		out = append(out, "orientation-requested=4")
	}
	switch opts.ColorMode {
	case "monochrome":
		out = append(out, "print-color-mode=monochrome")
	case "color":
		out = append(out, "print-color-mode=color")
	}
	if !opts.LaidOut {
		switch opts.Scaling {
		case "fit", "auto":
			out = append(out, "fit-to-page")
		case "fill":
			out = append(out, "fill")
		}
	}
	keys := make([]string, 0, len(opts.ExtraOptions))
	for key := range opts.ExtraOptions {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if value := strings.TrimSpace(opts.ExtraOptions[key]); value != "" {
			out = append(out, key+"="+value)
		}
	}
	return out
}

// RenderToRaw converts a PDF chunk into the printer-native stream using the
// queue's PPD and filter chain, then writes the result to dst. This is used
// before submitting to a raw CUPS queue so filters run in the app process
// (outside CUPS' restricted filter user).
func (c *Client) RenderToRaw(ctx context.Context, ppdQueue, src, dst string, opts PrintOptions) error {
	ppdPath := filepath.Join("/etc/cups/ppd", ppdQueue+".ppd")
	if _, err := os.Stat(ppdPath); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("%w: %s", ErrNoPPD, ppdPath)
		}
		return fmt.Errorf("read PPD %s: %w", ppdPath, err)
	}
	optionList := printOptionArgs(opts)
	if colorArgs := c.colorOptionArgs(ctx, ppdQueue, opts.ColorMode); len(colorArgs) > 0 {
		optionList = append(optionList, colorArgs...)
	}
	// Let cupsfilter run the whole PPD filter chain (pdftopdf -> gstoraster ->
	// printer filter) instead of invoking the last filter by hand. Filters such
	// as Epson's escpr-wrapper resolve their PPD through cupsGetPPD(), which
	// needs the real queue name in PRINTER; a hand-rolled exec only has a PPD
	// path and fails with "PPD file not found, or PPD file is broken".
	// -d binds the chain to the actual CUPS queue so that lookup succeeds.
	finalMIME := "printer/" + ppdQueue
	buildArgs := func(withDest bool) []string {
		args := []string{"-e"}
		if withDest {
			args = append(args, "-d", ppdQueue)
		}
		args = append(args, "-p", ppdPath, "-m", finalMIME)
		for _, opt := range optionList {
			args = append(args, "-o", opt)
		}
		return append(args, src)
	}
	runFilter := func(args []string) error {
		if forunner, ok := c.runner.(FileOutputRunner); ok {
			stderr, err := forunner.RunToFile(ctx, dst, "cupsfilter", args...)
			if err != nil {
				_ = os.Remove(dst)
				return fmt.Errorf("cupsfilter: %s: %w", strings.TrimSpace(stderr), err)
			}
			return nil
		}
		stream, stderr, err := c.runner.Run(ctx, "cupsfilter", args...)
		if err != nil {
			return fmt.Errorf("cupsfilter: %s: %w", strings.TrimSpace(stderr), err)
		}
		return os.WriteFile(dst, []byte(stream), 0o644)
	}

	if err := runFilter(buildArgs(true)); err != nil {
		// -d requires a live CUPS queue. Fall back to a local chain for PPDs
		// whose filter does not need to resolve the queue (e.g. rastertobrlaser).
		if errFallback := runFilter(buildArgs(false)); errFallback != nil {
			return errFallback
		}
	}
	return nil
}

// ClearJobHistory asks CUPS to drop completed job history and spool files.
func (c *Client) ClearJobHistory(ctx context.Context) error {
	args := []string{}
	if c.server != "" {
		args = append(args, "-h", c.server)
	}
	// Disabling history is what makes CUPS discard its existing completed
	// job records; re-enable it immediately so future jobs are retained.
	clearArgs := append(append([]string{}, args...), "PreserveJobHistory=No", "PreserveJobFiles=No")
	if _, stderr, err := c.runner.Run(ctx, "cupsctl", clearArgs...); err != nil {
		return fmt.Errorf("cupsctl clear: %s: %w", strings.TrimSpace(stderr), err)
	}
	restoreArgs := append(append([]string{}, args...), "PreserveJobHistory=Yes", "PreserveJobFiles=Yes")
	if _, stderr, err := c.runner.Run(ctx, "cupsctl", restoreArgs...); err != nil {
		return fmt.Errorf("cupsctl restore: %s: %w", strings.TrimSpace(stderr), err)
	}
	return nil
}

func (c *Client) Cancel(ctx context.Context, jobID string) error {
	_, stderr, err := c.command(ctx, "cancel", jobID)
	if err != nil {
		return fmt.Errorf("cancel failed: %s: %w", strings.TrimSpace(stderr), err)
	}
	return nil
}

func (c *Client) Pause(ctx context.Context, queue string) error {
	_, stderr, err := c.command(ctx, "cupsdisable", queue)
	return wrapErr("cupsdisable", stderr, err)
}

func (c *Client) Resume(ctx context.Context, queue string) error {
	_, stderr, err := c.command(ctx, "cupsenable", queue)
	return wrapErr("cupsenable", stderr, err)
}

func (c *Client) Accept(ctx context.Context, queue string) error {
	_, stderr, err := c.command(ctx, "cupsaccept", queue)
	return wrapErr("cupsaccept", stderr, err)
}

func (c *Client) Reject(ctx context.Context, queue string) error {
	_, stderr, err := c.command(ctx, "cupsreject", queue)
	return wrapErr("cupsreject", stderr, err)
}

// Purge cancels all jobs in a queue.
func (c *Client) Purge(ctx context.Context, queue string) error {
	_, stderr, err := c.command(ctx, "cancel", "-a", queue)
	if err == nil {
		return nil
	}
	// Some CUPS versions return non-zero when there was nothing to cancel.
	// Treat that as success if the queue has no active jobs left.
	if active, listErr := c.ListActiveJobs(ctx); listErr == nil {
		for _, job := range active {
			if job.Queue == queue {
				return wrapErr("cancel -a", stderr, err)
			}
		}
		return nil
	}
	return wrapErr("cancel -a", stderr, err)
}

func wrapErr(what, stderr string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s failed: %s: %w", what, strings.TrimSpace(stderr), err)
}

// AddPrinter creates a queue. If model is non-empty, -m is used; if ppdPath is
// non-empty, -P is used (explicit PPD file).
func (c *Client) AddPrinter(ctx context.Context, queue, deviceURI, model, ppdPath string) error {
	args := []string{"-p", queue, "-v", deviceURI, "-E"}
	if ppdPath != "" {
		args = append(args, "-P", ppdPath)
	} else if model != "" && model != "raw" {
		args = append(args, "-m", model)
	}
	_, stderr, err := c.command(ctx, "lpadmin", args...)
	return wrapErr("lpadmin", stderr, err)
}

func (c *Client) ModifyPrinter(ctx context.Context, queue, deviceURI string) error {
	_, stderr, err := c.command(ctx, "lpadmin", "-p", queue, "-v", deviceURI, "-E")
	return wrapErr("lpadmin", stderr, err)
}

func (c *Client) DeletePrinter(ctx context.Context, queue string) error {
	_, stderr, err := c.command(ctx, "lpadmin", "-x", queue)
	return wrapErr("lpadmin -x", stderr, err)
}

func (c *Client) SetDefault(ctx context.Context, queue string) error {
	_, stderr, err := c.command(ctx, "lpadmin", "-d", queue)
	return wrapErr("lpadmin -d", stderr, err)
}

// SetPrinterShared toggles the per-queue printer-is-shared option.
func (c *Client) SetPrinterShared(ctx context.Context, queue string, shared bool) error {
	value := "false"
	if shared {
		value = "true"
	}
	_, stderr, err := c.command(ctx, "lpadmin", "-p", queue, "-o", "printer-is-shared="+value)
	return wrapErr("lpadmin printer-is-shared", stderr, err)
}

// PPDOption is one selectable option from a PPD.
type PPDOption struct {
	Keyword     string   `json:"keyword"`
	Text        string   `json:"text"`
	Default     string   `json:"default"`
	Choices     []string `json:"choices"`
	ChoiceTexts []string `json:"choice_texts"`
}

// PaperArea is the printable region declared by the PPD for one PageSize.
// Values are in PostScript points and describe the paper and its margins.
type PaperArea struct {
	PageSize string  `json:"page_size"`
	Width    float64 `json:"width"`
	Height   float64 `json:"height"`
	Left     float64 `json:"left"`
	Bottom   float64 `json:"bottom"`
	Right    float64 `json:"right"`
	Top      float64 `json:"top"`
}

var (
	ppdPageSizeRE  = regexp.MustCompile(`^\*PageSize\s+([^/:\s]+)(?:/[^:]*)?:\s*"<</PageSize\[([0-9.]+)\s+([0-9.]+)\]`)
	ppdImageableRE = regexp.MustCompile(`^\*ImageableArea\s+([^/:\s]+)(?:/[^:]*)?:\s*"([0-9.\s]+)"`)
)

func parsePPDPaperAreas(data string) []PaperArea {
	type dims struct{ width, height float64 }
	pageDims := map[string]dims{}
	for _, line := range strings.Split(data, "\n") {
		m := ppdPageSizeRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		width, errW := strconv.ParseFloat(m[2], 64)
		height, errH := strconv.ParseFloat(m[3], 64)
		if errW == nil && errH == nil && width > 0 && height > 0 {
			pageDims[m[1]] = dims{width: width, height: height}
		}
	}
	out := make([]PaperArea, 0, len(pageDims))
	for _, line := range strings.Split(data, "\n") {
		m := ppdImageableRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		dim, ok := pageDims[m[1]]
		if !ok {
			continue
		}
		fields := strings.Fields(m[2])
		if len(fields) != 4 {
			continue
		}
		llx, e1 := strconv.ParseFloat(fields[0], 64)
		lly, e2 := strconv.ParseFloat(fields[1], 64)
		urx, e3 := strconv.ParseFloat(fields[2], 64)
		ury, e4 := strconv.ParseFloat(fields[3], 64)
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil {
			continue
		}
		out = append(out, PaperArea{
			PageSize: m[1], Width: dim.width, Height: dim.height,
			Left: llx, Bottom: lly, Right: dim.width - urx, Top: dim.height - ury,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PageSize < out[j].PageSize })
	return out
}

func (c *Client) PaperAreas(ctx context.Context, queue string) ([]PaperArea, error) {
	ppdPath := filepath.Join("/etc/cups/ppd", queue+".ppd")
	data, err := os.ReadFile(ppdPath)
	if err != nil {
		return nil, fmt.Errorf("read ppd %s: %w", ppdPath, err)
	}
	return parsePPDPaperAreas(string(data)), nil
}

var optionLineRE = regexp.MustCompile(`^([^/]+)/([^:]+):\s*(.*)$`)

// parsePPDOptions parses `lpoptions -l` output.
func parsePPDOptions(out string) []PPDOption {
	var opts []PPDOption
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		m := optionLineRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		opt := PPDOption{Keyword: strings.TrimSpace(m[1]), Text: strings.TrimSpace(m[2])}
		for _, choice := range strings.Fields(m[3]) {
			name := strings.TrimPrefix(choice, "*")
			if strings.HasPrefix(choice, "*") {
				opt.Default = name
			}
			opt.Choices = append(opt.Choices, name)
		}
		if len(opt.Choices) > 1 {
			opts = append(opts, opt)
		}
	}
	return opts
}

func (c *Client) PPDOptions(ctx context.Context, queue string) ([]PPDOption, error) {
	out, stderr, err := c.command(ctx, "lpoptions", "-p", queue, "-l")
	if err != nil {
		return nil, fmt.Errorf("lpoptions failed: %s: %w", strings.TrimSpace(stderr), err)
	}
	return parsePPDOptions(out), nil
}

// colorOptionArgs maps the generic color mode (color/monochrome) to the
// concrete PPD option used by the queue. Most PPDs call it ColorModel or
// ColorMode; EPSON ESC/P-R uses "Ink/Grayscale: COLOR MONO".
func (c *Client) colorOptionArgs(ctx context.Context, queue, colorMode string) []string {
	if colorMode != "color" && colorMode != "monochrome" {
		return nil
	}
	options, err := c.PPDOptions(ctx, queue)
	if err != nil {
		return nil
	}
	for _, opt := range options {
		keyword := strings.ToLower(opt.Keyword)
		text := strings.ToLower(opt.Text)
		relevant := strings.Contains(keyword, "color") || strings.Contains(keyword, "colour") ||
			keyword == "ink" || strings.Contains(text, "color") || strings.Contains(text, "colour") ||
			strings.Contains(text, "grayscale") || strings.Contains(text, "grey")
		if !relevant {
			continue
		}
		if choice := colorChoice(opt.Choices, colorMode); choice != "" {
			return []string{opt.Keyword + "=" + choice}
		}
	}
	return nil
}

func colorChoice(choices []string, colorMode string) string {
	for _, choice := range choices {
		lower := strings.ToLower(choice)
		if colorMode == "color" && (strings.Contains(lower, "color") || strings.Contains(lower, "colour") || lower == "rgb" || lower == "cmyk") {
			return choice
		}
		if colorMode == "monochrome" && (strings.Contains(lower, "mono") || strings.Contains(lower, "gray") || strings.Contains(lower, "grey") || strings.Contains(lower, "black")) {
			return choice
		}
	}
	return ""
}

// Model is one PPD entry from `lpinfo -m`.
type Model struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Driver      string `json:"driver"`
	Brand       string `json:"brand"`
}

// parseModelLines parses `lpinfo -m` output.
func parseModelLines(out string) []Model {
	var models []Model
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		name, desc := splitModelLine(line)
		if name == "" {
			continue
		}
		driver := modelDriver(name)
		models = append(models, Model{Name: name, Description: cleanModelDescription(desc), Driver: driver, Brand: brandFromDescription(cleanModelDescription(desc))})
	}
	return models
}

// splitModelLine separates the model name from its description. On macOS,
// lpinfo prints PPD file paths containing spaces, e.g.
// "Library/Printers/PPDs/Contents/Resources/Brother DCP-7060D CUPS.gz Brother DCP-7060D CUPS".
// The model name ends at .ppd/.drv/.gz; otherwise the first field is the name.
func splitModelLine(line string) (string, string) {
	if line == "everywhere" {
		return "everywhere", "IPP Everywhere"
	}
	for _, suffix := range []string{".gz", ".ppd", ".drv"} {
		needle := suffix + " "
		if idx := strings.Index(line, needle); idx >= 0 {
			return strings.TrimSpace(line[:idx+len(suffix)]), strings.TrimSpace(line[idx+len(needle):])
		}
	}
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return "", ""
	}
	return fields[0], strings.Join(fields[1:], " ")
}

func cleanModelDescription(desc string) string {
	// macOS's lpinfo includes the local PPD filename in the description, e.g.
	// "DCP-1510 series CUPS.gz Brother DCP-1510 series CUPS". Keep the human
	// readable tail.
	if idx := strings.Index(desc, " CUPS.gz "); idx >= 0 {
		desc = desc[idx+len(" CUPS.gz "):]
	}
	desc = strings.TrimSuffix(desc, " CUPS")
	return strings.TrimSpace(desc)
}

var brandNames = map[string]string{
	"brother": "Brother", "hp": "HP", "hewlett-packard": "HP", "canon": "Canon",
	"epson": "Epson", "samsung": "Samsung", "xerox": "Xerox", "lexmark": "Lexmark",
	"ricoh": "Ricoh", "kyocera": "Kyocera", "konica": "Konica", "minolta": "Konica",
	"dell": "Dell", "lenovo": "Lenovo", "pantum": "Pantum", "oki": "OKI", "sharp": "Sharp",
	"toshiba": "Toshiba", "fuji": "Fuji", "panasonic": "Panasonic", "konica-minolta": "Konica",
}

func brandFromDescription(desc string) string {
	fields := strings.Fields(desc)
	if len(fields) == 0 {
		return "其他"
	}
	// Prefer any known brand name anywhere in the description; some PPD
	// descriptions start with the model ("DCP-1510 series ... Brother ...").
	for _, field := range fields {
		clean := strings.ToLower(strings.Trim(field, ",;()[]{}"))
		if canonical, ok := brandNames[clean]; ok {
			return canonical
		}
	}
	first := strings.Trim(fields[0], ",;()[]")
	return first
}

func modelDriver(name string) string {
	switch {
	case strings.HasPrefix(name, "drv:///brlaser"):
		return "brlaser"
	case strings.HasPrefix(name, "drv:///"):
		trimmed := strings.TrimPrefix(name, "drv:///")
		if idx := strings.Index(trimmed, "."); idx > 0 {
			return trimmed[:idx]
		}
	case strings.HasPrefix(name, "foomatic:"):
		return "foomatic"
	case strings.HasPrefix(name, "foomatic-db"):
		return "foomatic"
	case name == "everywhere":
		return "everywhere"
	}
	if idx := strings.Index(name, ":"); idx > 0 {
		return name[:idx]
	}
	return "other"
}

func (c *Client) ListModels(ctx context.Context) ([]Model, error) {
	out, stderr, err := c.command(ctx, "lpinfo", "-m")
	if err != nil {
		return nil, fmt.Errorf("lpinfo -m failed: %s: %w", strings.TrimSpace(stderr), err)
	}
	return parseModelLines(out), nil
}

// Device is a discovered device from `lpinfo -v` / `lpinfo -l -v`.
type Device struct {
	Name      string `json:"name"`
	URI       string `json:"uri"`
	Kind      string `json:"kind"` // printer / scanner
	Transport string `json:"transport"`
	Model     string `json:"model"`
	DeviceID  string `json:"device_id"`
}

var deviceLineRE = regexp.MustCompile(`^(direct|network|serial|parallel)\s+(\S+)(?:\s+(.*))?$`)

func parseDeviceLines(out string) []Device {
	var devices []Device
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		m := deviceLineRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		d := Device{URI: m[2], Transport: m[1], Name: m[2], Kind: "printer"}
		// `lpinfo -v` also prints bare backend names such as "network ipp"
		// (a protocol capability, not a device). Keep only real URIs.
		if !strings.Contains(d.URI, "://") {
			continue
		}
		if d.Transport == "direct" && strings.HasPrefix(d.URI, "usb://") {
			d.Name = strings.TrimPrefix(d.URI, "usb://")
			if idx := strings.Index(d.Name, "?"); idx > 0 {
				d.Name = d.Name[:idx]
			}
		}
		devices = append(devices, d)
	}
	return devices
}

func (c *Client) ListDevices(ctx context.Context) ([]Device, error) {
	// dnssd/driverless discovery shells out to ippfind, which requires the
	// system Avahi stack. Print Portal browses mDNS itself, so keep CUPS to
	// the local and manually-addressed backends here.
	out, stderr, err := c.command(ctx, "lpinfo", "--exclude-schemes", "dnssd,driverless", "-v")
	if err != nil {
		return nil, fmt.Errorf("lpinfo -v failed: %s: %w", strings.TrimSpace(stderr), err)
	}
	return parseDeviceLines(out), nil
}

// ListUSBDevices asks only the USB backend, avoiding slow mDNS enumeration.
func (c *Client) ListUSBDevices(ctx context.Context) ([]Device, error) {
	out, stderr, err := c.command(ctx, "lpinfo", "--include-schemes", "usb", "-v")
	if err != nil {
		return nil, fmt.Errorf("lpinfo usb failed: %s: %w", strings.TrimSpace(stderr), err)
	}
	devices := parseDeviceLines(out)
	filtered := make([]Device, 0, len(devices))
	for _, d := range devices {
		if strings.HasPrefix(d.URI, "usb://") {
			filtered = append(filtered, d)
		}
	}
	return filtered, nil
}

// Scanner is a SANE scanner.
type Scanner struct {
	Name string `json:"name"`
	URI  string `json:"uri"`
}

var scanLineRE = regexp.MustCompile("device `([^']+)' is a (.+)")

// ParseScannerLines extracts scanners from `scanimage -L` output.
func ParseScannerLines(out string) []Scanner {
	// Non-nil so callers that serialise the result get [] instead of null.
	scanners := []Scanner{}
	for _, line := range strings.Split(out, "\n") {
		m := scanLineRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		scanners = append(scanners, Scanner{Name: strings.TrimSpace(m[2]), URI: strings.TrimSpace(m[1])})
	}
	return scanners
}

func parseScannerLines(out string) []Scanner {
	return ParseScannerLines(out)
}

func (c *Client) ListScanners(ctx context.Context) ([]Scanner, error) {
	out, stderr, err := c.command(ctx, "scanimage", "-L")
	if err != nil {
		return nil, fmt.Errorf("scanimage -L failed: %s: %w", strings.TrimSpace(stderr), err)
	}
	return parseScannerLines(out), nil
}

// CUPSConfig is the subset of cupsd.conf state surfaced by the admin console.
type CUPSConfig struct {
	ServerName         string `json:"server_name"`
	Ports              []int  `json:"ports"`
	WebInterface       bool   `json:"web_interface"`
	DefaultShared      bool   `json:"default_shared"`
	Browsing           bool   `json:"browsing"`
	LogLevel           string `json:"log_level"`
	MaxJobs            int    `json:"max_jobs"`
	PreserveJobHistory bool   `json:"preserve_job_history"`
	PreserveJobFiles   bool   `json:"preserve_job_files"`
}

// SetPPDOptions applies default options to a queue.
func (c *Client) SetPPDOptions(ctx context.Context, queue string, opts map[string]string) error {
	args := []string{"-p", queue}
	for k, v := range opts {
		args = append(args, "-o", k+"="+v)
	}
	_, stderr, err := c.command(ctx, "lpoptions", args...)
	return wrapErr("lpoptions", stderr, err)
}

// HoldJob holds a CUPS job.
func (c *Client) HoldJob(ctx context.Context, jobID string) error {
	_, stderr, err := c.command(ctx, "lp", "-i", jobID, "-H", "hold")
	return wrapErr("lp -H hold", stderr, err)
}

// ReleaseJob releases a held CUPS job.
func (c *Client) ReleaseJob(ctx context.Context, jobID string) error {
	_, stderr, err := c.command(ctx, "lp", "-i", jobID, "-H", "resume")
	return wrapErr("lp -H resume", stderr, err)
}

// RestartJob restarts a CUPS job.
func (c *Client) RestartJob(ctx context.Context, jobID string) error {
	_, stderr, err := c.command(ctx, "lp", "-i", jobID, "-H", "restart")
	return wrapErr("lp -H restart", stderr, err)
}

// ValidateConfig checks a cupsd.conf file with `cupsd -t`.
func (c *Client) ValidateConfig(ctx context.Context, path string) error {
	_, stderr, err := c.runner.Run(ctx, "cupsd", "-t", "-c", path)
	if err != nil {
		return fmt.Errorf("cupsd -t failed: %s: %w", strings.TrimSpace(stderr), err)
	}
	return nil
}

// Reload asks cupsd to reload its configuration.
func (c *Client) Reload(ctx context.Context) error {
	_, stderr, err := c.runner.Run(ctx, "pkill", "-HUP", "cupsd")
	if err != nil {
		return fmt.Errorf("reload cupsd failed: %s: %w", strings.TrimSpace(stderr), err)
	}
	return nil
}

// SetServerOption toggles a cupsctl server option.
func (c *Client) SetServerOption(ctx context.Context, option string, enabled bool) error {
	flag := "--" + option
	if !enabled {
		flag = "--no-" + option
	}
	_, stderr, err := c.runner.Run(ctx, "cupsctl", flag)
	if err != nil {
		return fmt.Errorf("cupsctl %s failed: %s: %w", flag, strings.TrimSpace(stderr), err)
	}
	return nil
}
