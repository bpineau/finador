// Package portfolio replays the ledger and values any scope of the patrimoine.
// It depends on domain only: prices come from the Book's market cache, currency
// conversion through the FX interface.
package portfolio

import (
	"fmt"
	"slices"

	"github.com/shopspring/decimal"

	"finador/internal/domain"
)

// Holding is the replayed quantity of one (account, asset) pair.
type Holding struct {
	Account *domain.Account
	Asset   *domain.Asset
	Qty     decimal.Decimal
}

// Holdings replays Buy/Sell up to asOf and returns the non-zero positions,
// in first-seen ledger order.
func Holdings(b *domain.Book, asOf domain.Date) []Holding {
	return holdings(b, Sorted(b), asOf)
}

func holdings(b *domain.Book, ordered []*domain.Transaction, asOf domain.Date) []Holding {
	type key struct {
		acc   domain.AccountID
		asset domain.AssetID
	}
	qty := map[key]decimal.Decimal{}
	var order []key
	for _, t := range ordered {
		if asOf.Before(t.Date) || t.Asset == "" {
			continue
		}
		k := key{t.Account, t.Asset}
		switch t.Kind {
		case domain.Buy:
			if _, seen := qty[k]; !seen {
				order = append(order, k)
			}
			qty[k] = qty[k].Add(t.Quantity)
		case domain.Sell:
			if _, seen := qty[k]; !seen {
				order = append(order, k)
			}
			qty[k] = qty[k].Sub(t.Quantity)
		}
	}
	var out []Holding
	for _, k := range order {
		if !qty[k].IsPositive() {
			continue // oversell = input error: never a negative position
		}
		acc, errA := b.Account(string(k.acc))
		asset, errB := b.Asset(string(k.asset))
		if errA != nil || errB != nil {
			continue // orphaned reference: ignored, the ledger stays the truth
		}
		out = append(out, Holding{Account: acc, Asset: asset, Qty: qty[k]})
	}
	return out
}

// Quantity replays the quantity of one asset inside one account at asOf.
func Quantity(b *domain.Book, acc domain.AccountID, asset domain.AssetID, asOf domain.Date) decimal.Decimal {
	return quantityExcluding(b, acc, asset, asOf, "")
}

func quantityExcluding(b *domain.Book, acc domain.AccountID, asset domain.AssetID, asOf domain.Date, skip domain.TxID) decimal.Decimal {
	q := decimal.Zero
	for _, t := range b.Transactions {
		if t.ID == skip || asOf.Before(t.Date) || t.Account != acc || t.Asset != asset {
			continue
		}
		switch t.Kind {
		case domain.Buy:
			q = q.Add(t.Quantity)
		case domain.Sell:
			q = q.Sub(t.Quantity)
		}
	}
	if q.IsNegative() {
		return decimal.Zero // oversell = input error: never a negative position
	}
	return q
}

// Sorted returns the ledger in replay order: (date, id).
func Sorted(b *domain.Book) []*domain.Transaction {
	return sorted(b, false)
}

// ClosingOrder returns movements before closing statements on the same day.
// Within each group, IDs keep the replay order for trades and repeated statements.
func ClosingOrder(b *domain.Book) []*domain.Transaction {
	return sorted(b, true)
}

func sorted(b *domain.Book, statementsLast bool) []*domain.Transaction {
	txs := slices.Clone(b.Transactions)
	slices.SortStableFunc(txs, func(x, y *domain.Transaction) int {
		if c := x.Date.Time().Compare(y.Date.Time()); c != 0 {
			return c
		}
		if statementsLast && (x.Kind == domain.Statement) != (y.Kind == domain.Statement) {
			if x.Kind == domain.Statement {
				return 1
			}
			return -1
		}
		switch {
		case x.ID < y.ID:
			return -1
		case x.ID > y.ID:
			return 1
		}
		return 0
	})
	return txs
}

// ValidateTransaction enforces the write-time transaction invariants shared by
// the CLI and web facades: nonnegative quantity and amount (zero amounts remain
// valid, including free shares and closed properties), positive quantity on
// trades, an asset on trades and dividends, and a positive holding on security
// statements. When replacing is non-empty (an edit), that previous version of
// the transaction is excluded from the holding check.
func ValidateTransaction(b *domain.Book, tx domain.Transaction, replacing domain.TxID) error {
	if tx.Amount.Amount.IsNegative() {
		return fmt.Errorf("invalid amount %s: amount must not be negative", tx.Amount.Amount)
	}
	if tx.Quantity.IsNegative() {
		return fmt.Errorf("invalid quantity %s: quantity must not be negative", tx.Quantity)
	}
	if (tx.Kind == domain.Buy || tx.Kind == domain.Sell) && !tx.Quantity.IsPositive() {
		return fmt.Errorf("quantity required for a %s", tx.Kind)
	}
	if (tx.Kind == domain.Buy || tx.Kind == domain.Sell || tx.Kind == domain.Dividend) && tx.Asset == "" {
		return fmt.Errorf("a %s requires an asset", tx.Kind)
	}
	if tx.Kind == domain.Statement && tx.Asset != "" {
		acc, err := b.Account(string(tx.Account))
		if err != nil {
			return err
		}
		asset, err := b.Asset(string(tx.Asset))
		if err != nil {
			return err
		}
		return checkSecurityStatement(b, acc, asset, tx.Date, replacing)
	}
	return nil
}

// CheckSecurityStatement refuses a valuation statement on a security that the
// account does not hold at that date. A security's quantity comes from its
// buys and sells only: such a statement would be read as the value of zero
// shares, and the holding would silently count for nothing. Buy it first
// (`asset buy`, at cost), then the statement re-prices it per share (D27).
func CheckSecurityStatement(b *domain.Book, acc *domain.Account, asset *domain.Asset, at domain.Date) error {
	return checkSecurityStatement(b, acc, asset, at, "")
}

func checkSecurityStatement(b *domain.Book, acc *domain.Account, asset *domain.Asset, at domain.Date, replacing domain.TxID) error {
	if asset.Kind != domain.Security || quantityExcluding(b, acc.ID, asset.ID, at, replacing).IsPositive() {
		return nil
	}
	return fmt.Errorf("%s holds no %s on %s: a security's quantity comes from its buys - record it first "+
		"(finador asset buy %q <qty> <total> %s --account %q), then set its value", acc.Name, asset.Name, at, asset.Name, at, acc.Name)
}
