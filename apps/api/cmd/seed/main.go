// Command seed creates a development tenant: organization, owner user, village, receiving
// bank account, default fee schedule, houses, current-month dues and (optionally) a LINE
// channel with one registered group.
//
//	go run ./cmd/seed -email admin@example.com -password 'change-me-please' \
//	    -bot-user-id Uxxxxxxxx -channel-id 2000000000 -channel-secret xxxxx -group-id Cxxxxxxxx
//
// MVP v1 has no tenant onboarding UI; production tenants are created with this command
// (without -demo-houses) until the settings screens exist.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/iYok2000/gybyte/apps/api/internal/auth"
	"github.com/iYok2000/gybyte/apps/api/internal/config"
	"github.com/iYok2000/gybyte/apps/api/internal/dbx"
	"github.com/iYok2000/gybyte/apps/api/internal/ledger"
	"github.com/iYok2000/gybyte/apps/api/internal/matching"
	"github.com/iYok2000/gybyte/apps/api/internal/platform"
	"github.com/iYok2000/gybyte/apps/api/internal/secure"
	"github.com/iYok2000/gybyte/apps/api/internal/tenant"
)

func main() {
	var (
		orgName       = flag.String("org", "นิติบุคคลหมู่บ้านตัวอย่าง", "organization name")
		orgKind       = flag.String("org-kind", "single_village", "single_village | management_company")
		email         = flag.String("email", "admin@example.com", "owner email")
		password      = flag.String("password", "", "owner password (>= 10 chars)")
		villageName   = flag.String("village", "หมู่บ้านตัวอย่าง", "village name")
		villageCode   = flag.String("village-code", "demo", "village code (unique per org)")
		bankCode      = flag.String("bank-code", "004", "receiving bank code (3 digits, EasySlip bank id)")
		bankAccount   = flag.String("bank-account", "1234567890", "receiving account number, digits only")
		bankName      = flag.String("bank-account-name", "นิติบุคคลหมู่บ้านตัวอย่าง", "receiving account name")
		rate          = flag.String("rate", "25", "default fee rate (baht per sq. wah per month)")
		demoHouses    = flag.Int("demo-houses", 20, "create houses 99/1..99/N with area 50-80 sq. wah (0 = none)")
		botUserID     = flag.String("bot-user-id", "", "LINE bot user id (webhook destination)")
		channelID     = flag.String("channel-id", "", "LINE Messaging API channel id")
		channelSecret = flag.String("channel-secret", "", "LINE channel secret")
		groupID       = flag.String("group-id", "", "LINE group id to register as active")
	)
	flag.Parse()
	if err := run(*orgName, *orgKind, *email, *password, *villageName, *villageCode, *bankCode, *bankAccount, *bankName,
		*rate, *demoHouses, *botUserID, *channelID, *channelSecret, *groupID); err != nil {
		fmt.Fprintln(os.Stderr, "seed:", err)
		os.Exit(1)
	}
}

func run(orgName, orgKind, email, password, villageName, villageCode, bankCode, bankAccount, bankName, rate string,
	demoHouses int, botUserID, channelID, channelSecret, groupID string) error {
	ctx := context.Background()
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	db, err := platform.NewPostgres(ctx, cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	cipher, err := secure.NewCipher(cfg.DataEncryptionKey)
	if err != nil {
		return err
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}

	return dbx.InTx(ctx, db, func(tx pgx.Tx) error {
		var orgID, villageID string
		if err := tx.QueryRow(ctx, `INSERT INTO organizations (name, kind) VALUES ($1, $2) RETURNING id`,
			orgName, orgKind).Scan(&orgID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO users (organization_id, email, password_hash, display_name, org_role)
			VALUES ($1, lower($2), $3, $4, 'owner')`, orgID, email, hash, "Owner"); err != nil {
			return fmt.Errorf("create user: %w", err)
		}
		if err := tx.QueryRow(ctx, `INSERT INTO villages (organization_id, name, code) VALUES ($1, $2, $3) RETURNING id`,
			orgID, villageName, villageCode).Scan(&villageID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO village_bank_accounts (village_id, bank_code, account_number, account_name)
			VALUES ($1, $2, $3, $4)`, villageID, bankCode, bankAccount, bankName); err != nil {
			return fmt.Errorf("bank account: %w", err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO fee_schedules (village_id, name, method, rate, is_default, effective_from)
			VALUES ($1, 'อัตรามาตรฐาน', 'per_sq_wah', $2::numeric, true, '2020-01-01')`, villageID, rate); err != nil {
			return err
		}
		for i := 1; i <= demoHouses; i++ {
			no := fmt.Sprintf("99/%d", i)
			key := matching.NormalizeHouseNo(no)
			if _, err := tx.Exec(ctx, `INSERT INTO houses (village_id, house_no, house_no_key, sub_no_key, area_sq_wah)
				VALUES ($1, $2, $3, $4, $5)`, villageID, no, key, matching.SubNo(key), 50+(i*7)%31); err != nil {
				return err
			}
		}
		if demoHouses > 0 {
			if _, err := ledger.GenerateDues(ctx, tx, villageID, tenant.MonthStart(time.Now(), cfg.QuotaTimezone)); err != nil {
				return err
			}
		}
		if botUserID != "" {
			enc, err := cipher.EncryptString(channelSecret)
			if err != nil {
				return err
			}
			var chRowID string
			if err := tx.QueryRow(ctx, `INSERT INTO line_channels (village_id, channel_id, bot_user_id, channel_secret_enc)
				VALUES ($1, $2, $3, $4) RETURNING id`, villageID, channelID, botUserID, enc).Scan(&chRowID); err != nil {
				return err
			}
			if groupID != "" {
				if _, err := tx.Exec(ctx, `INSERT INTO line_groups (village_id, line_channel_id, group_id, notice_sent_at)
					VALUES ($1, $2, $3, now())`, villageID, chRowID, groupID); err != nil {
					return err
				}
			}
		}
		fmt.Printf("organization=%s village=%s owner=%s\n", orgID, villageID, email)
		return nil
	})
}
