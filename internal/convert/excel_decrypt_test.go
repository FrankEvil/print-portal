package convert

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

func writeMinimalValidPDF(t *testing.T, path string) {
	t.Helper()
	objs := []string{
		"1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n",
		"2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n",
		"3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] >>\nendobj\n",
	}
	out := "%PDF-1.4\n"
	pos := make([]int, 0, len(objs))
	for _, obj := range objs {
		pos = append(pos, len(out))
		out += obj
	}
	xrefPos := len(out)
	out += "xref\n0 4\n0000000000 65535 f \n"
	for _, p := range pos {
		out += pad10(p) + " 00000 n \n"
	}
	out += "trailer\n<< /Size 4 /Root 1 0 R >>\nstartxref\n" + itoa(xrefPos) + "\n%%EOF\n"
	if err := os.WriteFile(path, []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
}

func pad10(n int) string {
	s := itoa(n)
	for len(s) < 10 {
		s = "0" + s
	}
	return s
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

func TestDecryptPDFRoundTrip(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain.pdf")
	enc := filepath.Join(dir, "encrypted.pdf")
	dec := filepath.Join(dir, "decrypted.pdf")
	writeMinimalValidPDF(t, plain)

	if NeedsPDFPassword(plain) {
		t.Fatal("plain PDF should not require password")
	}

	encConf := model.NewAESConfiguration("open123", "owner456", 256)
	if err := api.EncryptFile(plain, enc, encConf); err != nil {
		t.Fatalf("EncryptFile: %v", err)
	}
	if !NeedsPDFPassword(enc) {
		t.Fatal("encrypted PDF should require password")
	}

	// 空密码应返回 ErrPDFPasswordRequired
	if err := DecryptPDF(context.Background(), enc, dec, ""); !errors.Is(err, ErrPDFPasswordRequired) {
		t.Fatalf("empty password err = %v, want ErrPDFPasswordRequired", err)
	}

	// 错误密码应返回 ErrPDFWrongPassword
	if err := DecryptPDF(context.Background(), enc, dec, "wrong"); !errors.Is(err, ErrPDFWrongPassword) {
		t.Fatalf("wrong password err = %v, want ErrPDFWrongPassword", err)
	}

	// 正确密码应成功解密且产物不再需要密码
	if err := DecryptPDF(context.Background(), enc, dec, "open123"); err != nil {
		t.Fatalf("DecryptPDF with right password failed: %v", err)
	}
	if NeedsPDFPassword(dec) {
		t.Fatal("decrypted PDF still requires password")
	}
}

func TestPrepareExcelFitWidth(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "report.xlsx")
	dst := filepath.Join(dir, "report-fit.xlsx")

	cases := map[string]string{
		// 1. 既无 sheetPr 也无 pageSetup，有 pageMargins 和 drawing
		"xl/worksheets/sheet1.xml": `<?xml version="1.0" encoding="UTF-8"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData/><pageMargins left="0.7" right="0.7"/><drawing r:id="rId1"/></worksheet>`,
		// 2. 已有 sheetPr（含 tabColor）与已有 pageSetup（含 scale）
		"xl/worksheets/sheet2.xml": `<?xml version="1.0" encoding="UTF-8"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetPr><tabColor rgb="FF00FF00"/></sheetPr><sheetData/><pageSetup paperSize="9" scale="80" orientation="landscape"/></worksheet>`,
		// 3. 已有自闭合 <sheetPr/> 和 pageSetUpPr fitToPage="0"
		"xl/worksheets/sheet3.xml": `<?xml version="1.0" encoding="UTF-8"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetPr><pageSetUpPr fitToPage="0"/></sheetPr><sheetData/></worksheet>`,
		// 非工作表文件应原样保留
		"xl/workbook.xml": `<workbook/>`,
	}

	f, err := os.Create(src)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, content := range cases {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()

	if err := PrepareExcelFitWidth(src, dst); err != nil {
		t.Fatalf("PrepareExcelFitWidth: %v", err)
	}

	zr, err := zip.OpenReader(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()

	got := map[string]string{}
	for _, zf := range zr.File {
		rc, err := zf.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		got[zf.Name] = string(b)
	}

	for _, sheet := range []string{"xl/worksheets/sheet1.xml", "xl/worksheets/sheet2.xml", "xl/worksheets/sheet3.xml"} {
		body := got[sheet]
		if !strings.Contains(body, `fitToPage="1"`) {
			t.Errorf("%s missing fitToPage=1: %s", sheet, body)
		}
		if !strings.Contains(body, `fitToWidth="1"`) || !strings.Contains(body, `fitToHeight="0"`) {
			t.Errorf("%s missing fitToWidth=1/fitToHeight=0: %s", sheet, body)
		}
	}
	// sheet1 的 pageSetup 必须在 drawing 之前（遵守 OpenXML 顺序）
	if strings.Index(got["xl/worksheets/sheet1.xml"], "<pageSetup") > strings.Index(got["xl/worksheets/sheet1.xml"], "<drawing") {
		t.Errorf("sheet1 pageSetup placed after drawing: %s", got["xl/worksheets/sheet1.xml"])
	}
	// sheet2 应移除冲突的 scale="80" 且保留 orientation="landscape"
	if strings.Contains(got["xl/worksheets/sheet2.xml"], `scale="80"`) || !strings.Contains(got["xl/worksheets/sheet2.xml"], `orientation="landscape"`) {
		t.Errorf("sheet2 unexpected pageSetup: %s", got["xl/worksheets/sheet2.xml"])
	}
	if got["xl/workbook.xml"] != `<workbook/>` {
		t.Errorf("non-worksheet modified: %s", got["xl/workbook.xml"])
	}
}
