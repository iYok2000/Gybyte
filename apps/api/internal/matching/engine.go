package matching

import (
	"context"
	"encoding/hex"
	"strings"
	"unicode"

	"github.com/iYok2000/gybyte/apps/api/internal/dbx"
)

const (
	LayerText       = "text"
	LayerLineUser   = "line_user"
	LayerSenderName = "sender_name"
	LayerAdmin      = "admin"
)

// Decision is the matcher's answer for one slip.
type Decision struct {
	Houses []House
	Layer  string
	// Ambiguous: candidates exist but do not point to exactly one set of houses.
	Ambiguous bool
}

func (d Decision) Matched() bool { return len(d.Houses) > 0 }

// Inputs gathered for a slip before deciding.
type Inputs struct {
	Text       Resolution // layer 1 (already resolved against the directory)
	LineUser   []House    // layer 2 alias hits
	SenderName []House    // layer 3 alias hits
}

// Decide applies the three layers in order. Text wins when present (it is the resident's
// explicit statement and is the only layer that can name several houses). Alias layers
// only match when they point to exactly one house; when the LINE user alias points to
// several houses (one person owning two houses), the sender-name alias may break the tie.
func Decide(in Inputs) Decision {
	if in.Text.Ambiguous {
		return Decision{Ambiguous: true}
	}
	if len(in.Text.Houses) > 0 {
		return Decision{Houses: in.Text.Houses, Layer: LayerText}
	}
	if len(in.LineUser) == 1 {
		return Decision{Houses: in.LineUser, Layer: LayerLineUser}
	}
	if len(in.LineUser) > 1 {
		if hit := intersect(in.LineUser, in.SenderName); len(hit) == 1 {
			return Decision{Houses: hit, Layer: LayerSenderName}
		}
		return Decision{Ambiguous: true}
	}
	if len(in.SenderName) == 1 {
		return Decision{Houses: in.SenderName, Layer: LayerSenderName}
	}
	return Decision{Ambiguous: len(in.SenderName) > 1}
}

func intersect(a, b []House) []House {
	ids := map[string]bool{}
	for _, h := range b {
		ids[h.ID] = true
	}
	var out []House
	for _, h := range a {
		if ids[h.ID] {
			out = append(out, h)
		}
	}
	return out
}

var titles = []string{"นางสาว", "น.ส.", "นาย", "นาง", "MRS.", "MR.", "MS.", "MISS"}

func stripTitle(s string) string {
	s = strings.TrimSpace(s)
	up := strings.ToUpper(s)
	for _, p := range titles {
		if strings.HasPrefix(up, p) {
			return strings.TrimSpace(s[len(p):])
		}
	}
	return s
}

// NormalizeSenderName folds a bank account name for alias hashing: drops titles and
// punctuation, collapses spaces, upper-cases Latin letters.
func NormalizeSenderName(s string) string {
	s = strings.ToUpper(stripTitle(s))
	var b strings.Builder
	space := false
	for _, r := range s {
		switch {
		case unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			space = false
		case unicode.IsSpace(r) && !space && b.Len() > 0:
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}

// MaskName keeps the first word and the first character of the rest: "สมชาย ใจดี" -> "สมชาย ใ***".
func MaskName(s string) string {
	parts := strings.Fields(stripTitle(s))
	if len(parts) == 0 {
		return ""
	}
	out := parts[0]
	if len(parts) > 1 {
		r := []rune(parts[len(parts)-1])
		out += " " + string(r[0]) + "***"
	}
	return out
}

func HashKey(sum []byte) string { return hex.EncodeToString(sum) }

func LookupAliases(ctx context.Context, q dbx.Querier, villageID, aliasType, key string) ([]House, error) {
	if key == "" {
		return nil, nil
	}
	rows, err := q.Query(ctx, `
		SELECT DISTINCT h.id, h.house_no, h.house_no_key, h.sub_no_key
		FROM house_aliases a JOIN houses h ON h.village_id = a.village_id AND h.id = a.house_id
		WHERE a.village_id = $1 AND a.alias_type = $2 AND a.alias_key = $3 AND h.status = 'active'`,
		villageID, aliasType, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []House
	for rows.Next() {
		var h House
		if err := rows.Scan(&h.ID, &h.HouseNo, &h.Key, &h.SubKey); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// LoadDirectory reads the active houses of a village.
func LoadDirectory(ctx context.Context, q dbx.Querier, villageID string) (*Directory, error) {
	rows, err := q.Query(ctx, `SELECT id, house_no, house_no_key, sub_no_key FROM houses
		WHERE village_id = $1 AND status = 'active'`, villageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hs []House
	for rows.Next() {
		var h House
		if err := rows.Scan(&h.ID, &h.HouseNo, &h.Key, &h.SubKey); err != nil {
			return nil, err
		}
		hs = append(hs, h)
	}
	return NewDirectory(hs), rows.Err()
}

// RememberAlias upserts an alias; source is "admin_confirmed" or "auto_text".
// An admin confirmation upgrades an existing auto alias.
func RememberAlias(ctx context.Context, q dbx.Querier, villageID, houseID, aliasType, key, hint, source string, userID *string) error {
	if key == "" {
		return nil
	}
	_, err := q.Exec(ctx, `
		INSERT INTO house_aliases (village_id, house_id, alias_type, alias_key, display_hint, source, created_by)
		VALUES ($1, $2, $3, $4, NULLIF($5, ''), $6, $7)
		ON CONFLICT (village_id, alias_type, alias_key, house_id) DO UPDATE
		SET hit_count = house_aliases.hit_count + 1,
		    last_seen_at = now(),
		    source = CASE WHEN EXCLUDED.source = 'admin_confirmed' THEN 'admin_confirmed' ELSE house_aliases.source END`,
		villageID, houseID, aliasType, key, hint, source, userID)
	return err
}
