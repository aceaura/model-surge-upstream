package kiro

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"math/rand"
	"testing"
)

// noisePNG 造一张压不动的噪点 PNG,字节数≈像素量,稳定超 600KB 包体上限。
func noisePNG(t *testing.T, w, h int) string {
	t.Helper()
	rnd := rand.New(rand.NewSource(7))
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i] = byte(rnd.Intn(256))
		img.Pix[i+1] = byte(rnd.Intn(256))
		img.Pix[i+2] = byte(rnd.Intn(256))
		img.Pix[i+3] = 255
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func imageBlock(b64 string) object {
	return object{"type": "image", "source": object{"type": "base64", "media_type": "image/png", "data": b64}}
}

// 两张超限噪点图:旧行为整包硬拒(HTTP 0 根因),新行为图像级降载后
// 包体落进上限、图仍在且为可解码 JPEG,轮次不丢。
func TestOversizeImagesShrunkIntoPayloadLimit(t *testing.T) {
	a, b := noisePNG(t, 700, 500), noisePNG(t, 700, 500)
	root := object{"model": "claude-opus-5.5", "messages": []any{
		object{"role": "user", "content": []any{imageBlock(a), imageBlock(b), object{"type": "text", "text": "compare"}},
		},
	}}
	payload, _, err := convertRequest([]byte(jsonText(root)), "anthropic", "")
	if err != nil {
		t.Fatalf("oversize images must be shrunk, not rejected: %v", err)
	}
	if size := payloadSize(payload); size > maxPayloadBytes {
		t.Fatalf("payload %d > %d", size, maxPayloadBytes)
	}
	uim := obj(obj(obj(payload["conversationState"])["currentMessage"])["userInputMessage"])
	images := list(uim["images"])
	if len(images) != 2 {
		t.Fatalf("images lost: %d", len(images))
	}
	for _, raw := range images {
		img := obj(raw)
		if str(img["format"]) != "jpeg" {
			t.Fatalf("format = %v, want jpeg", img["format"])
		}
		raw, err := base64.StdEncoding.DecodeString(str(obj(img["source"])["bytes"]))
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := image.Decode(bytes.NewReader(raw)); err != nil {
			t.Fatalf("shrunk image not decodable: %v", err)
		}
	}
	if str(uim["content"]) == "" {
		t.Fatal("text lost")
	}
}

// 小图不动:未超限不走重编码,format 与字节原样。
func TestSmallImageUntouched(t *testing.T) {
	small := noisePNG(t, 8, 8)
	root := object{"model": "claude-opus-5.5", "messages": []any{
		object{"role": "user", "content": []any{imageBlock(small)}},
	}}
	payload, _, err := convertRequest([]byte(jsonText(root)), "anthropic", "")
	if err != nil {
		t.Fatal(err)
	}
	uim := obj(obj(obj(payload["conversationState"])["currentMessage"])["userInputMessage"])
	img := obj(list(uim["images"])[0])
	if str(img["format"]) != "png" || str(obj(img["source"])["bytes"]) != small {
		t.Fatal("small image must pass through untouched")
	}
}