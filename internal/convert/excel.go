package convert

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// ConvertOptions 控制文档转 PDF 的可选行为。
type ConvertOptions struct {
	// ExcelFitWidth 为 true 时，将电子表格所有列缩放到单页宽（纵向自动分页）。
	ExcelFitWidth bool
	// PDFPassword 为加密 PDF 的打开密码，仅在本次转换期间使用，不持久化。
	PDFPassword string
}

// IsExcelPath 判断路径后缀是否为电子表格文件。
func IsExcelPath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".xlsx", ".xls", ".ods":
		return true
	default:
		return false
	}
}

// ToPDFWithOptions 按指定选项把输入文档转换为 PDF。
func (c *Converter) ToPDFWithOptions(ctx context.Context, src, dst string, opts ConvertOptions) error {
	switch Detect(src) {
	case KindPDF:
		if opts.PDFPassword != "" || NeedsPDFPassword(src) {
			return DecryptPDF(ctx, src, dst, opts.PDFPassword)
		}
		return copyFile(src, dst)
	case KindImage:
		return c.imageToPDF(ctx, src, dst)
	case KindOffice:
		if opts.ExcelFitWidth && IsExcelPath(src) {
			return c.excelFitWidthToPDF(ctx, src, dst)
		}
		return c.officeToPDF(ctx, src, dst)
	case KindPostscript:
		return run(ctx, "ps2pdf", src, dst)
	default:
		return fmt.Errorf("unsupported file type: %s", filepath.Base(src))
	}
}

func (c *Converter) excelFitWidthToPDF(ctx context.Context, src, dst string) error {
	tmpDir, err := os.MkdirTemp("", "print-portal-excel-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	ext := strings.ToLower(filepath.Ext(src))
	xlsxSrc := src
	if ext != ".xlsx" {
		// 先用 LibreOffice 把 .xls / .ods 转为 .xlsx，再统一注入单页宽分页配置。
		converted, convErr := c.officeConvertTo(ctx, src, tmpDir, "xlsx")
		if convErr != nil {
			return c.officeToPDF(ctx, src, dst)
		}
		xlsxSrc = converted
	}
	patched := filepath.Join(tmpDir, "fitwidth.xlsx")
	if err := PrepareExcelFitWidth(xlsxSrc, patched); err != nil {
		return c.officeToPDF(ctx, src, dst)
	}
	return c.officeToPDF(ctx, patched, dst)
}

func (c *Converter) officeConvertTo(ctx context.Context, src, outDir, format string) (string, error) {
	bin := ""
	for _, candidate := range []string{"soffice", "libreoffice"} {
		if _, err := execLookPath(candidate); err == nil {
			bin = candidate
			break
		}
	}
	if bin == "" {
		return "", fmt.Errorf("LibreOffice not found")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", err
	}
	profileDir := filepath.Join(os.TempDir(), fmt.Sprintf("libo_%d_%d", os.Getpid(), time.Now().UnixNano()))
	defer os.RemoveAll(profileDir)
	envFlag := "-env:UserInstallation=file://" + profileDir
	if err := run(ctx, bin, "--headless", "--norestore", envFlag, "--convert-to", format, "--outdir", outDir, src); err != nil {
		return "", err
	}
	base := strings.TrimSuffix(filepath.Base(src), filepath.Ext(src)) + "." + format
	produced := filepath.Join(outDir, base)
	if _, err := os.Stat(produced); err != nil {
		return "", fmt.Errorf("converted %s not found: %w", format, err)
	}
	return produced, nil
}

// PrepareExcelFitWidth 复制 .xlsx 并为每个工作表注入「所有列缩放到一页宽、纵向自动分页」属性。
func PrepareExcelFitWidth(src, dst string) error {
	zr, err := zip.OpenReader(src)
	if err != nil {
		return fmt.Errorf("open xlsx: %w", err)
	}
	defer zr.Close()

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	outFile, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer outFile.Close()

	zw := zip.NewWriter(outFile)
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			zw.Close()
			return err
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			zw.Close()
			return err
		}
		if isWorksheetXML(f.Name) {
			data = patchWorksheetFitWidth(data)
		}
		header := f.FileHeader
		header.CompressedSize64 = 0
		header.UncompressedSize64 = 0
		header.CRC32 = 0
		w, err := zw.CreateHeader(&header)
		if err != nil {
			zw.Close()
			return err
		}
		if _, err := w.Write(data); err != nil {
			zw.Close()
			return err
		}
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return outFile.Sync()
}

func isWorksheetXML(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasPrefix(lower, "xl/worksheets/sheet") && strings.HasSuffix(lower, ".xml")
}

var (
	reWorksheetOpen = regexp.MustCompile(`<worksheet\b[^>]*>`)
	reSheetPrSelf   = regexp.MustCompile(`<sheetPr\b([^>]*)/>`)
	reSheetPrOpen   = regexp.MustCompile(`<sheetPr\b[^>]*>`)
	rePageSetUpPr   = regexp.MustCompile(`<pageSetUpPr\b([^>]*)/?>`)
	reFitToPageAttr = regexp.MustCompile(`\bfitToPage="[^"]*"`)
	rePageSetup     = regexp.MustCompile(`<pageSetup\b([^>]*)(/?)>`)
	reFitWidthAttr  = regexp.MustCompile(`\bfitToWidth="[^"]*"`)
	reFitHeightAttr = regexp.MustCompile(`\bfitToHeight="[^"]*"`)
	reScaleAttr     = regexp.MustCompile(`\bscale="[^"]*"`)
	rePageMargins   = regexp.MustCompile(`<pageMargins\b[^>]*/>`)
)

// patchWorksheetFitWidth 按 OpenXML 顺序规范确保 sheetPr.pageSetUpPr.fitToPage="1"
// 且 pageSetup.fitToWidth="1" fitToHeight="0"。
func patchWorksheetFitWidth(raw []byte) []byte {
	xmlStr := string(raw)

	// 1. 注入或更新 <sheetPr><pageSetUpPr fitToPage="1"/></sheetPr>
	switch {
	case rePageSetUpPr.MatchString(xmlStr):
		xmlStr = rePageSetUpPr.ReplaceAllStringFunc(xmlStr, func(tag string) string {
			if reFitToPageAttr.MatchString(tag) {
				return reFitToPageAttr.ReplaceAllString(tag, `fitToPage="1"`)
			}
			if strings.HasSuffix(tag, "/>") {
				return strings.TrimSuffix(tag, "/>") + ` fitToPage="1"/>`
			}
			return strings.TrimSuffix(tag, ">") + ` fitToPage="1">`
		})
	case reSheetPrSelf.MatchString(xmlStr):
		xmlStr = reSheetPrSelf.ReplaceAllString(xmlStr, `<sheetPr$1><pageSetUpPr fitToPage="1"/></sheetPr>`)
	case reSheetPrOpen.MatchString(xmlStr):
		loc := reSheetPrOpen.FindStringIndex(xmlStr)
		if loc != nil {
			xmlStr = xmlStr[:loc[1]] + `<pageSetUpPr fitToPage="1"/>` + xmlStr[loc[1]:]
		}
	default:
		loc := reWorksheetOpen.FindStringIndex(xmlStr)
		if loc != nil {
			xmlStr = xmlStr[:loc[1]] + `<sheetPr><pageSetUpPr fitToPage="1"/></sheetPr>` + xmlStr[loc[1]:]
		}
	}

	// 2. 注入或更新 <pageSetup fitToWidth="1" fitToHeight="0"/>
	if rePageSetup.MatchString(xmlStr) {
		xmlStr = rePageSetup.ReplaceAllStringFunc(xmlStr, func(tag string) string {
			// 移除显式 scale 属性以免覆盖 fitToWidth 行为
			out := reScaleAttr.ReplaceAllString(tag, "")
			out = setOrAppendXMLAttr(out, reFitWidthAttr, "fitToWidth", "1")
			out = setOrAppendXMLAttr(out, reFitHeightAttr, "fitToHeight", "0")
			return out
		})
	} else {
		inserted := false
		if loc := rePageMargins.FindStringIndex(xmlStr); loc != nil {
			xmlStr = xmlStr[:loc[1]] + `<pageSetup fitToWidth="1" fitToHeight="0"/>` + xmlStr[loc[1]:]
			inserted = true
		}
		if !inserted {
			// 按 OpenXML schema 顺序，优先插在 pageSetup 后续元素之前
			anchors := []string{"<headerFooter", "<rowBreaks", "<colBreaks", "<customProperties", "<cellWatches", "<ignoredErrors", "<drawing", "<legacyDrawing", "<picture", "<oleObjects", "<tableParts", "<extLst", "</worksheet>"}
			for _, anchor := range anchors {
				if idx := strings.Index(xmlStr, anchor); idx >= 0 {
					xmlStr = xmlStr[:idx] + `<pageSetup fitToWidth="1" fitToHeight="0"/>` + xmlStr[idx:]
					inserted = true
					break
				}
			}
		}
		if !inserted {
			return bytes.Clone(raw)
		}
	}
	return []byte(xmlStr)
}

func setOrAppendXMLAttr(tag string, re *regexp.Regexp, attr, val string) string {
	replacement := fmt.Sprintf(`%s="%s"`, attr, val)
	if re.MatchString(tag) {
		return re.ReplaceAllString(tag, replacement)
	}
	if strings.HasSuffix(tag, "/>") {
		return strings.TrimSuffix(tag, "/>") + " " + replacement + "/>"
	}
	return strings.TrimSuffix(tag, ">") + " " + replacement + ">"
}
