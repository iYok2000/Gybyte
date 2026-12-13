// Package matching links a verified slip to one or more houses.
//
// Layers, strongest first:
//  1. text   - house numbers typed by the same LINE user in the same group, shortly before
//     the slip or within MATCH_GRACE_SECONDS after it (or later, after the bot asks)
//  2. line_user   - house_aliases by LINE userId
//  3. sender_name - house_aliases by HMAC of the sender account name on the slip
package matching

import (
	"regexp"
	"strings"
	"unicode"
)

// NormalizeHouseNo converts Thai digits and strips spaces: " ๙๙ / ๑๒ " -> "99/12".
func NormalizeHouseNo(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= '๐' && r <= '๙':
			b.WriteRune('0' + (r - '๐'))
		case unicode.IsSpace(r):
		default:
			b.WriteRune(r)
		}
	}
	return strings.ToUpper(b.String())
}

// SubNo returns the part after the last "/" ("12" for "99/12"), or the whole key.
func SubNo(key string) string {
	if i := strings.LastIndexByte(key, '/'); i >= 0 && i < len(key)-1 {
		return key[i+1:]
	}
	return key
}

var (
	numberRun = regexp.MustCompile(`\d+(?:\s*/\s*\d+)*`)
	// Numbers right after these words are street/soi/moo/phone numbers, not houses.
	skipBefore = regexp.MustCompile(`(?i)(ซอย|ซ\.|ถนน|ถ\.|หมู่|ม\.|โทร|tel|เบอร์|ชั้น|ห้อง)\s*$`)
	// Numbers right before these words are amounts or counts, not houses.
	skipAfter = regexp.MustCompile(`^\s*(บาท|฿|thb|เดือน|งวด|ปี|คน|ครั้ง|โมง|น\.|นาที)`)
)

// ExtractCandidates pulls house-number-like tokens out of a chat message. Only these
// tokens are kept; the message text itself is discarded (PDPA).
func ExtractCandidates(text string) []string {
	text = NormalizeDigitsOnly(text)
	seen := map[string]bool{}
	var out []string
	for _, loc := range numberRun.FindAllStringIndex(text, -1) {
		tok := NormalizeHouseNo(text[loc[0]:loc[1]])
		before, after := text[:loc[0]], text[loc[1]:]
		if skipBefore.MatchString(before) || skipAfter.MatchString(strings.ToLower(after)) {
			continue
		}
		// Amounts like "1,500" or "1500.00" and phone numbers.
		if loc[0] > 0 && (text[loc[0]-1] == ',' || text[loc[0]-1] == '.') {
			continue
		}
		if len(after) > 0 && (after[0] == ',' || after[0] == '.') && len(after) > 1 && after[1] >= '0' && after[1] <= '9' {
			continue
		}
		tooLong := false
		for _, part := range strings.Split(tok, "/") {
			if len(part) == 0 || len(part) > 5 {
				tooLong = true
			}
		}
		if tooLong || seen[tok] {
			continue
		}
		seen[tok] = true
		out = append(out, tok)
		if len(out) == 10 {
			break
		}
	}
	return out
}

// NormalizeDigitsOnly converts Thai digits to ASCII and leaves everything else.
func NormalizeDigitsOnly(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '๐' && r <= '๙' {
			return '0' + (r - '๐')
		}
		return r
	}, s)
}

// House is the minimal house record the matcher needs.
type House struct {
	ID      string
	HouseNo string
	Key     string
	SubKey  string
}

// Directory indexes a village's active houses for candidate lookup.
type Directory struct {
	byKey map[string]House
	bySub map[string][]House
}

func NewDirectory(houses []House) *Directory {
	d := &Directory{byKey: map[string]House{}, bySub: map[string][]House{}}
	for _, h := range houses {
		d.byKey[h.Key] = h
		d.bySub[h.SubKey] = append(d.bySub[h.SubKey], h)
	}
	return d
}

// Resolution is the outcome of resolving text candidates against the directory.
type Resolution struct {
	Houses    []House
	Ambiguous bool // at least one token matched more than one house (e.g. "12" -> 99/12 and 100/12)
}

func (d *Directory) Resolve(candidates []string) Resolution {
	var res Resolution
	seen := map[string]bool{}
	add := func(h House) {
		if !seen[h.ID] {
			seen[h.ID] = true
			res.Houses = append(res.Houses, h)
		}
	}
	for _, c := range candidates {
		if h, ok := d.byKey[c]; ok {
			add(h)
			continue
		}
		if strings.Contains(c, "/") {
			// "99/12" typed but stored as "12": fall back to the sub number.
			c = SubNo(c)
			if h, ok := d.byKey[c]; ok {
				add(h)
				continue
			}
		}
		switch hs := d.bySub[c]; len(hs) {
		case 0:
		case 1:
			add(hs[0])
		default:
			res.Ambiguous = true
		}
	}
	return res
}
