package printmode

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"os"
	"path/filepath"
	"sort"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// LongImageOptions 控制长图分页切割与纸张排版参数。
type LongImageOptions struct {
	PaperWidthMM  float64
	PaperHeightMM float64
	MarginMM      float64
	// Cuts 是归一化 (0, 1) 的纵向分页线位置；为空时按纸张可打印比例自动均分。
	Cuts []float64
}

// LongImageResult 描述长图分页合成结果。
type LongImageResult struct {
	PageCount int       `json:"page_count"`
	Cuts      []float64 `json:"cuts"`
}

// ComposeLongImage 按给定的纵向分页线把单张长图切成多页标准 PDF。
func ComposeLongImage(_ context.Context, srcPath, outPDF, workDir string, opts LongImageOptions) (LongImageResult, error) {
	if opts.PaperWidthMM <= 0 {
		opts.PaperWidthMM = A4WidthMM
	}
	if opts.PaperHeightMM <= 0 {
		opts.PaperHeightMM = A4HeightMM
	}
	if opts.MarginMM < 0 {
		opts.MarginMM = 0
	}
	maxMargin := math.Min(opts.PaperWidthMM, opts.PaperHeightMM) * 0.25
	if opts.MarginMM > maxMargin {
		opts.MarginMM = maxMargin
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return LongImageResult{}, err
	}

	img, err := decodeImage(srcPath)
	if err != nil {
		return LongImageResult{}, fmt.Errorf("无法读取图片: %w", err)
	}
	bounds := img.Bounds()
	srcW, srcH := bounds.Dx(), bounds.Dy()
	if srcW <= 0 || srcH <= 0 {
		return LongImageResult{}, fmt.Errorf("图片尺寸无效")
	}

	pageW, pageH := mmToPx(opts.PaperWidthMM), mmToPx(opts.PaperHeightMM)
	marginPx := mmToPx(opts.MarginMM)
	boxW := pageW - 2*marginPx
	boxH := pageH - 2*marginPx
	if boxW <= 0 || boxH <= 0 {
		return LongImageResult{}, fmt.Errorf("纸张有效打印区域过小")
	}

	cuts := normalizeCuts(opts.Cuts)
	if len(cuts) == 0 {
		// 默认按满宽时单页可容纳的图片像素高度均分
		sliceH := float64(srcW) * (float64(boxH) / float64(boxW))
		if sliceH > 0 && float64(srcH) > sliceH*1.05 {
			pages := int(math.Ceil(float64(srcH) / sliceH))
			for i := 1; i < pages; i++ {
				y := (float64(i) * sliceH) / float64(srcH)
				if y > 0.01 && y < 0.99 {
					cuts = append(cuts, y)
				}
			}
		}
	}

	// 由 [0, cuts..., 1] 构成所有像素切片区间
	stops := make([]int, 0, len(cuts)+2)
	stops = append(stops, bounds.Min.Y)
	for _, c := range cuts {
		y := bounds.Min.Y + int(math.Round(c*float64(srcH)))
		if y > stops[len(stops)-1]+4 && y < bounds.Max.Y-4 {
			stops = append(stops, y)
		}
	}
	stops = append(stops, bounds.Max.Y)

	sheets := make([]string, 0, len(stops)-1)
	sizes := make([]PageSize, 0, len(stops)-1)
	for i := 0; i < len(stops)-1; i++ {
		y0, y1 := stops[i], stops[i+1]
		segH := y1 - y0
		if segH <= 0 {
			continue
		}
		segRect := image.Rect(bounds.Min.X, y0, bounds.Max.X, y1)
		canvas := image.NewRGBA(image.Rect(0, 0, pageW, pageH))
		draw.Draw(canvas, canvas.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)

		// 等比缩放进可打印区，顶部居中对齐（符合阅读分页视觉习惯）
		scale := math.Min(float64(boxW)/float64(srcW), float64(boxH)/float64(segH))
		dstW := int(math.Round(float64(srcW) * scale))
		dstH := int(math.Round(float64(segH) * scale))
		if dstW < 1 {
			dstW = 1
		}
		if dstH < 1 {
			dstH = 1
		}
		dstX := marginPx + (boxW-dstW)/2
		dstY := marginPx
		dstRect := image.Rect(dstX, dstY, dstX+dstW, dstY+dstH)
		xdraw.CatmullRom.Scale(canvas, dstRect, img, segRect, draw.Over, nil)

		sheetPath := filepath.Join(workDir, fmt.Sprintf("long-%03d.jpg", len(sheets)+1))
		if err := writeJPEG(canvas, sheetPath); err != nil {
			return LongImageResult{}, err
		}
		sheets = append(sheets, sheetPath)
		sizes = append(sizes, PageSize{WidthMM: opts.PaperWidthMM, HeightMM: opts.PaperHeightMM})
	}

	if err := mergeImageSheets(sheets, sizes, outPDF); err != nil {
		return LongImageResult{}, err
	}
	return LongImageResult{PageCount: len(sheets), Cuts: cuts}, nil
}

func normalizeCuts(raw []float64) []float64 {
	if len(raw) == 0 {
		return nil
	}
	filtered := make([]float64, 0, len(raw))
	for _, v := range raw {
		if !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0.005 && v < 0.995 {
			filtered = append(filtered, v)
		}
	}
	sort.Float64s(filtered)
	out := make([]float64, 0, len(filtered))
	for _, v := range filtered {
		if len(out) == 0 || v-out[len(out)-1] >= 0.005 {
			out = append(out, v)
		}
	}
	return out
}
