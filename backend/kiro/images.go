package kiro

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/jpeg"
	_ "image/gif"
	_ "image/png"
	"sort"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// 图像级降载(2026-12-01):Kiro 原生负载上限 600KB(KiroaaS
// KIRO_MAX_PAYLOAD_BYTES 同口径),base64 内嵌图片是超限主因——参考实现
// 只截工具文本/弹历史,图片永远留在 currentMessage,带图请求必硬拒。
// 本网关刻意分歧:超限时先把图片缩像素重编码 JPEG(保轮次保文字),
// 压不进再走原有的弹历史兜底。对话页与转发面共用此路径。

// imageSlot 闭包原位回写一张内嵌图:base64 字节与 format 字段一起换。
type imageSlot struct {
	size int
	get  func() string
	set  func(b64 string)
}

// imageSlotsOf 收历史轮与当前轮 userInputMessage.images 的全部内嵌图,
// 按 base64 长度从大到小(先缩最大的,收益最高)。
func imageSlotsOf(payload object) []imageSlot {
	state := obj(payload["conversationState"])
	slots := []imageSlot{}
	collect := func(entry any) {
		user := obj(obj(entry)["userInputMessage"])
		for _, raw := range list(user["images"]) {
			img := obj(raw)
			src := obj(img["source"])
			if src == nil {
				continue
			}
			b64, _ := src["bytes"].(string)
			if b64 == "" {
				continue
			}
			slots = append(slots, imageSlot{
				size: len(b64),
				get:  func() string { return str(obj(img["source"])["bytes"]) },
				set: func(nb64 string) {
					obj(img["source"])["bytes"] = nb64
					img["format"] = "jpeg"
				},
			})
		}
	}
	for _, entry := range list(state["history"]) {
		collect(entry)
	}
	collect(state["currentMessage"])
	sort.SliceStable(slots, func(i, j int) bool { return slots[i].size > slots[j].size })
	return slots
}

// 缩像素/降质量阶梯:先保尺寸降质量,再逐步缩尺寸,与前端压缩器同思路。
var imageShrinkAttempts = []struct {
	scale   float64
	quality int
}{
	{1.0, 80}, {1.0, 60}, {0.7, 60}, {0.5, 60}, {0.5, 45}, {0.35, 45},
}

// shrinkImageB64 把一张 base64 图按阶梯重编码,返回首个让整包落进
// maxPayloadBytes 的候选;base64 字母表无 JSON 转义,长度差即包体差,
// 不必反复 marshal 全量。全阶梯仍超则返回最小候选(交给弹历史兜底);
// 解不开码返回 false 不动原图。
func shrinkImageB64(b64 string, currentSize int) (string, bool) {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", false
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", false
	}
	// JPEG 无 alpha:透明底合成白色,与前端压缩器同口径。
	flat := image.NewRGBA(image.Rect(0, 0, src.Bounds().Dx(), src.Bounds().Dy()))
	draw.Draw(flat, flat.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(flat, flat.Bounds(), src, src.Bounds().Min, draw.Over)

	best, bestLen := "", 0
	for _, at := range imageShrinkAttempts {
		frame := flat
		if at.scale != 1.0 {
			w := int(float64(flat.Bounds().Dx()) * at.scale)
			h := int(float64(flat.Bounds().Dy()) * at.scale)
			if w < 1 {
				w = 1
			}
			if h < 1 {
				h = 1
			}
			dst := image.NewRGBA(image.Rect(0, 0, w, h))
			draw.ApproxBiLinear.Scale(dst, dst.Bounds(), flat, flat.Bounds(), draw.Over, nil)
			frame = dst
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, frame, &jpeg.Options{Quality: at.quality}); err != nil {
			continue
		}
		nb64 := base64.StdEncoding.EncodeToString(buf.Bytes())
		if best == "" || len(nb64) < bestLen {
			best, bestLen = nb64, len(nb64)
		}
		if currentSize-len(b64)+len(nb64) <= maxPayloadBytes {
			return nb64, true
		}
	}
	if best == "" {
		return "", false
	}
	return best, true
}