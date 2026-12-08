package printmode

import (
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/pdfcpu/pdfcpu/pkg/api"
)

func TestComposeLongImageAutoAndManualCuts(t *testing.T) {
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "tall.png")
	// 造一张 600 × 2400 的 1:4 彩色长图
	img := image.NewRGBA(image.Rect(0, 0, 600, 2400))
	for y := 0; y < 2400; y++ {
		c := color.RGBA{uint8((y * 255) / 2400), 120, 210, 255}
		for x := 0; x < 600; x++ {
			img.Set(x, y, c)
		}
	}
	f, err := os.Create(imgPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()

	// 1. 自动按 A4 比例切片，1:4 长图应切成 3 页
	autoOut := filepath.Join(dir, "auto.pdf")
	autoRes, err := ComposeLongImage(context.Background(), imgPath, autoOut, filepath.Join(dir, "w1"), LongImageOptions{
		PaperWidthMM:  A4WidthMM,
		PaperHeightMM: A4HeightMM,
		MarginMM:      8,
	})
	if err != nil {
		t.Fatalf("auto ComposeLongImage: %v", err)
	}
	if autoRes.PageCount < 2 {
		t.Fatalf("auto PageCount = %d, want >= 2", autoRes.PageCount)
	}
	n, err := api.PageCountFile(autoOut)
	if err != nil || n != autoRes.PageCount {
		t.Fatalf("auto pdf page count = %d (err=%v), want %d", n, err, autoRes.PageCount)
	}

	// 2. 指定手动分页线 [0.25, 0.7] -> 应严格生成 3 页
	manualOut := filepath.Join(dir, "manual.pdf")
	manualRes, err := ComposeLongImage(context.Background(), imgPath, manualOut, filepath.Join(dir, "w2"), LongImageOptions{
		PaperWidthMM:  A4WidthMM,
		PaperHeightMM: A4HeightMM,
		MarginMM:      5,
		Cuts:          []float64{0.7, 0.25, 0.2501}, // 乱序 + 过近点应自动归一
	})
	if err != nil {
		t.Fatalf("manual ComposeLongImage: %v", err)
	}
	if manualRes.PageCount != 3 || len(manualRes.Cuts) != 2 {
		t.Fatalf("manual result = %+v, want 3 pages and 2 cuts", manualRes)
	}
	n2, err := api.PageCountFile(manualOut)
	if err != nil || n2 != 3 {
		t.Fatalf("manual pdf page count = %d (err=%v), want 3", n2, err)
	}
}
