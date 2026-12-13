// Package dbx has small shared helpers for pgx.
package dbx

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Querier is satisfied by *pgxpool.Pool and pgx.Tx.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// InTx runs fn in a transaction and commits when fn returns nil.
func InTx(ctx context.Context, pool *pgxpool.Pool, fn func(pgx.Tx) error) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func IsUniqueViolation(err error, constraint string) bool {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return constraint == "" || pe.ConstraintName == constraint
	}
	return false
}

func IsNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

// Satang is an amount of Thai baht in 1/100 units. Money is never handled as float in the
// ledger; SQL reads amounts with (col * 100)::bigint and writes them with $n::numeric.
type Satang int64

func FromBaht(f float64) Satang {
	if f >= 0 {
		return Satang(f*100 + 0.5)
	}
	return Satang(f*100 - 0.5)
}

// String renders the numeric literal, e.g. 150050 -> "1500.50".
func (s Satang) String() string {
	sign := ""
	v := int64(s)
	if v < 0 {
		sign, v = "-", -v
	}
	return fmt.Sprintf("%s%d.%02d", sign, v/100, v%100)
}

// Baht renders a display string with thousands separators, e.g. "1,500.50".
func (s Satang) Baht() string {
	str := s.String()
	neg := strings.HasPrefix(str, "-")
	str = strings.TrimPrefix(str, "-")
	whole, frac, _ := strings.Cut(str, ".")
	n, _ := strconv.Atoi(whole)
	w := strconv.Itoa(n)
	var b strings.Builder
	for i, r := range w {
		if i > 0 && (len(w)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	out := b.String() + "." + frac
	if neg {
		return "-" + out
	}
	return out
}

func (s Satang) Float() float64 { return float64(s) / 100 }
