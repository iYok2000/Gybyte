// Package slip turns an image from a LINE group into a verified bank transfer:
// QR pre-scan (free, local) -> duplicate check -> EasySlip v2 verification.
package slip

import (
	"bytes"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"regexp"
	"strings"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
	_ "golang.org/x/image/webp"
)

// ErrNoQR means the image has no readable slip QR code. The worker stays silent and does
// not call any paid API.
var ErrNoQR = errors.New("slip: no slip QR code in image")

// QRScanner decodes the QR payload from an image. It is an interface so a faster decoder
// (e.g. a zbar/OpenCV sidecar) can replace gozxing later.
type QRScanner interface {
	Scan(img []byte) (string, error)
}

type GozxingScanner struct{}

func (GozxingScanner) Scan(data []byte) (string, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return "", ErrNoQR // not a decodable image: treat like "not a slip"
	}
	bmp, err := gozxing.NewBinaryBitmapFromImage(img)
	if err != nil {
		return "", ErrNoQR
	}
	reader := qrcode.NewQRCodeReader()
	hints := map[gozxing.DecodeHintType]interface{}{
		gozxing.DecodeHintType_TRY_HARDER: true,
	}
	res, err := reader.Decode(bmp, hints)
	if err != nil {
		return "", ErrNoQR
	}
	payload := strings.TrimSpace(res.GetText())
	if !LooksLikeSlipPayload(payload) {
		return "", ErrNoQR
	}
	return payload, nil
}

var alnum = regexp.MustCompile(`^[0-9A-Za-z]+$`)

// LooksLikeSlipPayload rejects QR codes that are clearly not Thai bank slip QRs, such as
// URLs, LINE add-friend codes and PromptPay payment QRs (EMVCo "000201..."), so they never
// reach the paid verification API. EasySlip accepts payloads of 1-128 characters.
func LooksLikeSlipPayload(p string) bool {
	if len(p) < 20 || len(p) > 128 || !alnum.MatchString(p) {
		return false
	}
	if strings.HasPrefix(p, "000201") {
		return false
	}
	return true
}

// TransRefFromPayload extracts the bank transaction reference from a Thai slip
// verification QR. The QR is EMVCo-style TLV: tag 00 holds nested tags
// 00 (API id), 01 (sending bank code) and 02 (transaction reference); tag 51 is the
// country code. Returns "" when the layout is not recognized; callers then rely on the
// payload hash and on EasySlip's own duplicate check.
func TransRefFromPayload(p string) string {
	top, ok := parseTLV(p)
	if !ok {
		return ""
	}
	inner, ok := parseTLV(top["00"])
	if !ok {
		return ""
	}
	return inner["02"]
}

func parseTLV(s string) (map[string]string, bool) {
	out := map[string]string{}
	for i := 0; i < len(s); {
		if i+4 > len(s) {
			return nil, false
		}
		tag := s[i : i+2]
		n := 0
		for _, c := range s[i+2 : i+4] {
			if c < '0' || c > '9' {
				return nil, false
			}
			n = n*10 + int(c-'0')
		}
		i += 4
		if i+n > len(s) {
			return nil, false
		}
		out[tag] = s[i : i+n]
		i += n
	}
	return out, len(out) > 0
}
