package convert

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

func init() {
	// 避免 pdfcpu 在容器无家目录或只读环境中尝试创建配置目录。
	api.DisableConfigDir()
}

var (
	// ErrPDFPasswordRequired 表示 PDF 受打开密码保护，但未提供密码。
	ErrPDFPasswordRequired = errors.New("该 PDF 已加密，请输入打开密码")
	// ErrPDFWrongPassword 表示提供的 PDF 密码不正确。
	ErrPDFWrongPassword = errors.New("PDF 打开密码不正确")
)

var execLookPath = exec.LookPath

// NeedsPDFPassword 判断 PDF 是否需要用户提供打开密码才能读取。
// 仅有权限限制（空打开密码即可打开）的 PDF 会返回 false。
func NeedsPDFPassword(pdfPath string) bool {
	f, err := os.Open(pdfPath)
	if err != nil {
		return false
	}
	defer f.Close()
	conf := model.NewDefaultConfiguration()
	conf.ValidationMode = model.ValidationRelaxed
	ctx, err := api.ReadContext(f, conf)
	if err != nil {
		return isPasswordError(err)
	}
	if ctx == nil || ctx.Encrypt == nil {
		return false
	}
	// 能以空密码顺利通过 ReadContext 往往说明只有权限密码，再用空密码验证一次读取权限。
	if _, err := f.Seek(0, 0); err != nil {
		return true
	}
	if _, err := api.PDFInfo(f, filepath.Base(pdfPath), nil, conf); err != nil {
		return isPasswordError(err)
	}
	return false
}

// DecryptPDF 使用给定密码将加密 PDF 解密输出为无密码 PDF。
// 若源文件未加密，直接拷贝到目标路径；密码缺失或错误返回语义化错误。
func DecryptPDF(ctx context.Context, src, dst, password string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	conf := model.NewDefaultConfiguration()
	conf.ValidationMode = model.ValidationRelaxed
	conf.UserPW = password
	conf.OwnerPW = password

	// 先检测源文件是否真的加密，未加密直接复制，避免改写普通 PDF。
	if password == "" && !NeedsPDFPassword(src) {
		return copyFile(src, dst)
	}
	if password == "" && NeedsPDFPassword(src) {
		return ErrPDFPasswordRequired
	}

	if err := api.DecryptFile(src, dst, conf); err == nil {
		return nil
	} else {
		_ = os.Remove(dst)
		if strings.Contains(strings.ToLower(err.Error()), "not encrypted") {
			return copyFile(src, dst)
		}
		if isPasswordError(err) {
			// 某些非标加密文件 pdfcpu 可能验证失败，若本机装了 gs 再用 gs 尝试一次以确认是否真的密码错。
			if gsErr := decryptWithGS(ctx, src, dst, password); gsErr == nil {
				return nil
			}
			_ = os.Remove(dst)
			return ErrPDFWrongPassword
		}
		// 非密码类解析异常尝试 gs 兜底
		if gsErr := decryptWithGS(ctx, src, dst, password); gsErr == nil {
			return nil
		}
		_ = os.Remove(dst)
		return fmt.Errorf("解密 PDF 失败: %w", err)
	}
}

func decryptWithGS(ctx context.Context, src, dst, password string) error {
	if _, err := execLookPath("gs"); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "gs", "-q", "-dNOPAUSE", "-dBATCH", "-dPDFSTOPONERROR",
		"-sDEVICE=pdfwrite",
		"-sPDFPassword="+password,
		"-sOutputFile="+dst,
		src)
	out, err := cmd.CombinedOutput()
	lower := strings.ToLower(string(out))
	if err != nil {
		return fmt.Errorf("gs decrypt: %w: %s", err, strings.TrimSpace(string(out)))
	}
	// 防御部分 Ghostscript 版本在密码错误时仍以退出码 0 退出并输出空白页的行为。
	if strings.Contains(lower, "password did not work") || strings.Contains(lower, "cannot decrypt") {
		return ErrPDFWrongPassword
	}
	return nil
}

func isPasswordError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "password") ||
		strings.Contains(msg, "encrypted") ||
		strings.Contains(msg, "authentication")
}
