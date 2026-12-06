package cli

import (
	"fmt"

	"github.com/shopspring/decimal"
	"github.com/spf13/cobra"

	"finador/internal/domain"
	"finador/internal/portfolio"
)

func flowCmd(a *app, use string, kind domain.TxKind, short, example string) *cobra.Command {
	var ccy, note string
	cmd := &cobra.Command{
		Use:     use + " <account> <amount> [date]",
		Short:   short,
		Example: example,
		Args:    cobra.RangeArgs(2, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.mutate(func(b *domain.Book) error {
				acc, err := b.Account(args[0])
				if err != nil {
					return err
				}
				amount, err := decimal.NewFromString(args[1])
				if err != nil {
					return fmt.Errorf("invalid amount %q: %w", args[1], err)
				}
				date := domain.Today()
				if len(args) == 3 {
					if date, err = domain.ParseDate(args[2]); err != nil {
						return err
					}
				}
				effectiveCcy, err := currencyOr(ccy, acc.Currency)
				if err != nil {
					return err
				}
				candidate := domain.Transaction{
					Date: date, Account: acc.ID, Kind: kind,
					Amount: domain.Money{Amount: amount, Currency: effectiveCcy},
					Note:   note,
				}
				if err := portfolio.ValidateTransaction(b, candidate, ""); err != nil {
					return err
				}
				tx := b.Add(candidate)
				fmt.Fprintf(cmd.OutOrStdout(), "[%s] %s %s: %s on %s\n", tx.ID, tx.Kind, acc.Name, tx.Amount, tx.Date)
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&ccy, "ccy", "", "currency (default: account currency)")
	cmd.Flags().StringVar(&note, "note", "", "free note")
	return cmd
}
