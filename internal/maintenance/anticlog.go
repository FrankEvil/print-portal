package maintenance

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/liuzhaojun/print-portal/internal/cups"
	"github.com/liuzhaojun/print-portal/internal/job"
	"github.com/liuzhaojun/print-portal/internal/storage"
)

// AntiClogScheduler 负责喷墨打印机的智能闲置防堵头定时维护。
type AntiClogScheduler struct {
	store   *storage.Store
	cups    *cups.Client
	jobs    *job.Manager
	dataDir string
	logger  *log.Logger
	nowFn   func() time.Time
}

func NewAntiClog(store *storage.Store, cupsClient *cups.Client, jobs *job.Manager, dataDir string, logger *log.Logger) *AntiClogScheduler {
	return &AntiClogScheduler{
		store:   store,
		cups:    cupsClient,
		jobs:    jobs,
		dataDir: dataDir,
		logger:  logger,
		nowFn:   time.Now,
	}
}

// Start 在后台按固定周期巡检启用了防堵头维护的打印机。
func (s *AntiClogScheduler) Start(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(2 * time.Minute):
	}
	s.CheckOnce(ctx)
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.CheckOnce(ctx)
		}
	}
}

// CheckOnce 执行一轮闲置检测，返回本次触发的维护任务数。
func (s *AntiClogScheduler) CheckOnce(ctx context.Context) int {
	printers, err := s.store.ListPrinters()
	if err != nil {
		s.logger.Printf("anti-clog list printers: %v", err)
		return 0
	}
	now := s.nowFn()
	var queueStates map[string]cups.PrinterStatus
	triggered := 0
	for i := range printers {
		p := &printers[i]
		if !p.AntiClogEnabled {
			continue
		}
		if !InWindow(now, p.AntiClogWindow) {
			continue
		}
		idleDays := p.AntiClogIdleDays
		if idleDays < 1 {
			idleDays = 5
		}
		lastActivity := s.lastActivityAt(p)
		if now.Sub(lastActivity) < time.Duration(idleDays)*24*time.Hour {
			continue
		}
		if queueStates == nil {
			queueStates = make(map[string]cups.PrinterStatus)
			cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			list, lerr := s.cups.ListPrinters(cctx)
			cancel()
			if lerr == nil {
				for _, info := range list {
					queueStates[info.Name] = info
				}
			}
		}
		if info, ok := queueStates[p.PPDQueue]; ok && info.State == "stopped" {
			_ = s.store.RecordPrinterAntiClogRun(p.ID, "", "打印机暂停或离线，已跳过本次自动维护")
			continue
		}
		if _, err := s.Trigger(ctx, p); err != nil {
			s.logger.Printf("anti-clog trigger %s: %v", p.Name, err)
			_ = s.store.RecordPrinterAntiClogRun(p.ID, "", err.Error())
			continue
		}
		triggered++
	}
	return triggered
}

func (s *AntiClogScheduler) lastActivityAt(p *storage.Printer) time.Time {
	var latest time.Time
	if t, err := s.store.LastCompletedJobAt(p.ID); err == nil && t.After(latest) {
		latest = t
	}
	if p.AntiClogLastAt != "" {
		if t, err := time.Parse(time.RFC3339, p.AntiClogLastAt); err == nil && t.After(latest) {
			latest = t
		}
	}
	// 刚开启且从未打印过时，以配置更新时间为起算点，避免保存开关后立刻自动吐纸。
	if latest.IsZero() {
		if t, err := time.Parse(time.RFC3339, p.UpdatedAt); err == nil {
			latest = t
		} else if t, err := time.Parse(time.RFC3339, p.CreatedAt); err == nil {
			latest = t
		}
	}
	return latest
}

// Trigger 为指定打印机生成极简 CMYK 防堵彩条 PDF 并提交异步打印任务。
func (s *AntiClogScheduler) Trigger(_ context.Context, p *storage.Printer) (*storage.Job, error) {
	now := s.nowFn()
	uploadsDir := filepath.Join(s.dataDir, "uploads")
	if err := os.MkdirAll(uploadsDir, 0o755); err != nil {
		return nil, err
	}
	pdfBytes := GenerateAntiClogPDF(p.Name, now)
	dst := filepath.Join(uploadsDir, fmt.Sprintf("%d-anti-clog.pdf", now.UnixNano()))
	if err := os.WriteFile(dst, pdfBytes, 0o644); err != nil {
		return nil, err
	}
	j := &storage.Job{
		PrinterID:     p.ID,
		Source:        "maintenance",
		Filename:      "喷头防堵维护页.pdf",
		PrintMode:     "maintenance",
		PageParity:    "all",
		OutputOrder:   "normal",
		Duplex:        "one-sided",
		Copies:        1,
		PaperSize:     "A4",
		Orientation:   "portrait",
		ColorMode:     "color",
		Scaling:       "fit",
		PPDOptions:    "{}",
		LayoutOptions: "{}",
		Status:        "pending",
		StoredPath:    dst,
	}
	if err := s.store.CreateJob(j); err != nil {
		_ = os.Remove(dst)
		return nil, err
	}
	_ = s.store.RecordPrinterAntiClogRun(p.ID, now.Format(time.RFC3339), "")
	if s.jobs != nil {
		s.jobs.Wake()
	}
	return j, nil
}

// ParseWindow 解析并校验 "HH:MM-HH:MM" 格式的时间窗口。
func ParseWindow(window string) (int, int, error) {
	parts := strings.Split(strings.TrimSpace(window), "-")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("时间段格式应为 HH:MM-HH:MM，例如 09:00-21:00")
	}
	start, err := parseClockMinutes(parts[0])
	if err != nil {
		return 0, 0, err
	}
	end, err := parseClockMinutes(parts[1])
	if err != nil {
		return 0, 0, err
	}
	if start == end {
		return 0, 0, fmt.Errorf("开始时间与结束时间不能相同")
	}
	return start, end, nil
}

func parseClockMinutes(raw string) (int, error) {
	pieces := strings.Split(strings.TrimSpace(raw), ":")
	if len(pieces) != 2 {
		return 0, fmt.Errorf("时间格式不正确: %s", raw)
	}
	h, err1 := strconv.Atoi(pieces[0])
	m, err2 := strconv.Atoi(pieces[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, fmt.Errorf("时间范围无效: %s", raw)
	}
	return h*60 + m, nil
}

// InWindow 判断指定时刻是否处于允许唤醒打印的时间段内。
func InWindow(t time.Time, window string) bool {
	start, end, err := ParseWindow(window)
	if err != nil {
		return true
	}
	cur := t.Hour()*60 + t.Minute()
	if start < end {
		return cur >= start && cur <= end
	}
	return cur >= start || cur <= end
}

// GenerateAntiClogPDF 生成一份顶部约 2.2cm 的极简 DeviceCMYK 四色彩条维护页（A4），
// 用原生 CMYK 通道分别唤醒青/品红/黄/黑四组喷嘴，最大限度节省纸墨。
func GenerateAntiClogPDF(printerName string, at time.Time) []byte {
	label := sanitizePDFASCII(fmt.Sprintf("Print Portal Anti-Clog | %s | %s", printerName, at.Format("2006-01-02 15:04")))
	var stream bytes.Buffer
	// 顶部提示小字（纯 K 黑色，A4 高度 842pt，从距顶约 24pt 处开始）
	stream.WriteString("0 0 0 1 k\n")
	stream.WriteString(fmt.Sprintf("BT /F1 8 Tf 36 812 Td (%s) Tj ET\n", label))

	// 四组独立 DeviceCMYK 彩条（每组含 100% 实色条 + 45% 浅色条 + 网格细线），总高度仅约 44pt (~1.55cm)
	type channel struct {
		name string
		full string
		half string
	}
	channels := []channel{
		{name: "C", full: "1 0 0 0", half: "0.45 0 0 0"},
		{name: "M", full: "0 1 0 0", half: "0 0.45 0 0"},
		{name: "Y", full: "0 0 1 0", half: "0 0 0.45 0"},
		{name: "K", full: "0 0 0 1", half: "0 0 0 0.45"},
	}
	const (
		startX = 36.0
		barW   = 122.0
		gapX   = 12.0
		barY   = 784.0
		barH   = 10.0
	)
	for i, ch := range channels {
		x := startX + float64(i)*(barW+gapX)
		// 100% 实色条
		stream.WriteString(fmt.Sprintf("%s k %.1f %.1f %.1f %.1f re f\n", ch.full, x, barY, barW, barH))
		// 45% 中间调条
		stream.WriteString(fmt.Sprintf("%s k %.1f %.1f %.1f %.1f re f\n", ch.half, x, barY-12, barW, 8.0))
		// 精细喷嘴断线自检斜线
		stream.WriteString(fmt.Sprintf("%s K 0.6 w %.1f %.1f m %.1f %.1f l S\n", ch.full, x, barY-18, x+barW, barY-18))
		stream.WriteString("0 0 0 1 k\n")
		stream.WriteString(fmt.Sprintf("BT /F1 7 Tf %.1f %.1f Td (%s) Tj ET\n", x, barY+13, ch.name))
	}

	content := stream.Bytes()
	objs := []string{
		"1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n",
		"2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n",
		"3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>\nendobj\n",
		"4 0 obj\n<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>\nendobj\n",
		fmt.Sprintf("5 0 obj\n<< /Length %d >>\nstream\n%sendstream\nendobj\n", len(content), content),
	}

	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, obj := range objs {
		offsets[i] = out.Len()
		out.WriteString(obj)
	}
	xref := out.Len()
	out.WriteString(fmt.Sprintf("xref\n0 %d\n0000000000 65535 f \n", len(objs)+1))
	for _, off := range offsets {
		out.WriteString(fmt.Sprintf("%010d 00000 n \n", off))
	}
	out.WriteString(fmt.Sprintf("trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref))
	return out.Bytes()
}

func sanitizePDFASCII(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < 32 || r > 126 {
			b.WriteByte('?')
			continue
		}
		if r == '(' || r == ')' || r == '\\' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}
