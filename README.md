# finador

A personal, encrypted wealth tracker in a single Go binary - think Finary or a
Yahoo Finance portfolio, but **yours**: every account, security, property and cash
balance lives in **one encrypted file** on your machine, usable from the **command
line and the web** alike.

```
$ finador value
portfolio - 2026-06-10
LINE      GROSS           TAX          NET
equities  18050.00 EUR    361.20 EUR   17688.80 EUR
property  450000.00 EUR   9000.00 EUR  441000.00 EUR
cash      18010.00 EUR    0.00 EUR     18010.00 EUR
TOTAL     486060.00 EUR   9361.20 EUR  476698.80 EUR
```

- **One encrypted file.** Argon2id + AES-256-GCM, atomic writes with a `.bak`,
  password prompted once and optionally cached in the macOS Keychain per terminal.
- **Tax envelopes.** Every account carries its tax rule - `gains:18.6%` (only the
  gain beyond your contributions is taxed, à la PEA/CTO) or `value:20%` (the whole
  value is taxed, à la PER). Everything can be shown **gross, estimated tax, net**.
- **Any asset.** Listed securities (Yahoo quotes, automatic dividends, FX crossed
  through USD), cash balances by dated statements, and arbitrary properties by
  dated estimates.
- **Real performance.** TWR (the growth of your assets, deposits and
  withdrawals neutralized - the figure Yahoo or Finary would show), CAGR,
  volatility, Sharpe, Sortino, max drawdown - per period, per scope.
- **Curves everywhere.** Braille charts in the terminal, server-rendered SVG on the
  web. Zero JavaScript, zero external resources.

Build (Go ≥ 1.26, nothing else - pure Go, no CGo, no JS toolchain):

```sh
go build -trimpath -o bin/finador ./cmd/finador
```

## Quick start

```sh
finador init                                            # creates ~/.local/share/finador/finador.fin
finador account add "PEA Zephyr" --tax gains:18.6%
finador account add "Savings"

finador asset add CW8.PA --alias cw8 --group equities/world   # resolved via Yahoo
finador cash deposit "PEA Zephyr" 5000 2026-01-10           # external contribution
finador asset buy cw8 10 @550 2026-06-01 --account "PEA Zephyr"
finador cash set Savings 11250                                 # observed balance

finador asset add "Country house" --kind property --group property
finador asset set "Country house" 450000 --account Savings

finador value              # gross, estimated tax and net (the default)
finador perf equities      # TWR, gain, CAGR, vol, Sharpe, Sortino, maxDD
finador chart --net        # braille curve in the terminal
finador serve              # full web app on http://127.0.0.1:8451
```

## Recipes

Copy-pasteable sequences for the situations that actually come up. Everything is
noun-first (`account`, `asset`, `cash`, `tx`); run any command with `--help` to see
its flags and an example. For a full from-scratch setup of an existing portfolio, see
[tutorial.md](tutorial.md).

### Which command do I use?

The whole model fits in one table. The crux: **`deposit`/`withdraw` move *external*
cash in and out of an envelope (a contribution/withdrawal - neutral for
performance); `set` records an *observed* value or balance, and the change since the
previous `set` counts as performance.**

| You want to… | Command | Effect on performance |
|---|---|---|
| Buy/sell a quoted security (quantity + price) | `asset buy` / `asset sell` | a trade, builds the cost basis |
| A dividend received / a fee paid on a security | `asset dividend` / `asset fee` | income / cost |
| Record the **observed value** of a property or unlisted holding | `asset set` | change vs the previous value = **performance** |
| Move cash in/out of an envelope (contribution, transfer, what a purchase spent) | `cash deposit` / `cash withdraw` | **neutral** |
| Record the **observed balance** of an envelope | `cash set` | change vs the previous balance = **performance** |

The first `asset set` / `cash set` on an account is treated as an *acquisition* (an
external flow), not as performance - only later changes count, except for a
property: every re-estimate of a property is a re-declaration, an external flow
too.

**Cash never moves on its own**: buys, sells, dividends and fees leave a declared
balance strictly alone. Recording a purchase and recording the cash it consumed
are two independent statements.

### Declaring a holding - two equivalent ways

There are **two interchangeable ways** to declare an asset and record activity on it.
They reach the **same end state** - pick whichever fits the moment.

**A. Declare, then record** - set the asset up once (alias, group, ISIN…), then trade it:

```sh
finador asset add CW8.PA --alias cw8 --group equities/world
finador asset buy cw8 100 90000 --account "PEA Zephyr" --label core
```

**B. One shot** - `buy` creates the security on the fly (Yahoo-resolved), accepting the
**same** `--alias`/`--group` at creation and `--label` for the position:

```sh
finador asset buy CW8.PA 100 90000 --account "PEA Zephyr" --group equities/world --alias cw8 --label core
```

Both leave you with the asset declared (alias `cw8`, group `equities/world`), the buy
recorded, and the position tagged `core` - they are equivalent. `asset dividend` and
`asset fee` auto-create the same way. Reach for **A** when setting several assets up
first, or for **ISIN-only funds** (no Yahoo ticker) and **properties**
(`--kind property`) - which only `asset add` can create; reach for **B** for quick entry
of a quoted security.

### Fix a missing group or label after the fact

If you traded an asset before declaring it (path B above), it shows up as "ungrouped".
Fix it in one command; no transactions are touched.

```sh
# assign a group to an asset that landed ungrouped
finador asset edit GTWR --group actions/world

# tag a position (account x asset pair) with a label
finador label add tech --asset GTWR --account "Mon CTO"
```

`asset edit` also accepts `--name`, `--ticker`, `--isin`, `--add-alias`, `--withholding`,
`--ccy` - any combination, only the flags you pass change.

### Onboard a seasoned account (existing holdings, no history to backfill)

You're starting with a **full PEA**: ~150,000 € contributed over the years, now
worth ~170,000 €, fully invested in a couple of funds. You won't retrace every
trade. The cash didn't stay as cash - you bought shares - so declare today's
**positions**, not a cash balance. Your broker statement gives you, per line, the
**quantity** held and the **amount you invested** (its cost basis / PRU).

```sh
finador account add "PEA Zephyr" --tax gains:18.6%

# asset buy <asset> <shares held> <amount you invested> - straight off your statement.
# For ticker-quoted securities you don't need a separate `asset add`: buy creates them
# on the fly, resolving the name and currency from Yahoo. Tag a position inline with --label.
finador asset buy CW8.PA 100 90000 --account "PEA Zephyr" --group equities/world --alias cw8 --label core
finador asset buy "Convex et Expansion" 50 60000 --account "PEA Zephyr"

# Use `asset add` explicitly for ISIN-only funds (no Yahoo ticker), properties, or to
# set extra metadata (ISIN, withholding tax, aliases) before the first buy.
finador asset add "Convex et Expansion" --isin FR0011111111

finador refresh    # live prices → current value = shares × price
```

`finador value` then values your positions at the live price (~170,000 €) with
the envelope's taxable basis at what you invested (90k + 60k = **150,000 €**), so only
the ~20,000 € gain is taxed - and future growth is taxed on the new excess
automatically. You also get the real **composition**: per-fund allocation, live price
tracking, and `perf` per fund / `--label`.

- **Basis = what you put in.** A `TaxOnGains` envelope's basis is the sum of its `buy`
  costs. For a buy-and-hold PEA that equals your *versements*. If internal churn or
  dividend reinvestment made your cost basis differ from your real versements, enter
  the buys so that their totals add up to the versements (adjust one buy's total):
  the basis is exactly that sum. Do not anchor it with a `cash deposit`: cash is
  declarative and a buy never spends it, so the deposit would stay in the envelope as
  cash on top of the funds, counted twice in the gross value.
- **A fund with no Yahoo quote?** Value it with `finador asset set "<fund>" <current
  value>` instead of relying on `refresh` (the statement is the price fallback).

**Honest note:** you didn't backfill the trades, so the historical gain isn't
attributed to `perf` (finador has no history to compute it from) - only moves **after**
this declaration show up in performance. The tax is exact regardless. Buy dates are
approximate; for a euro account they don't change the basis.

### Invest cash into the market - the everyday move

The move you make most once set up. Key rule: **a declared holding is never a gain** - a
`buy` is capital deployed at that day's market value, so it reads 0 %, not +100 %.

```sh
# MANDATORY - just record the buys. This IS the whole operation (buy creates the asset
# on the fly via its Yahoo ticker; @100 = unit price, a bare number = total).
finador asset buy CW8.PA   200 @100 --account "CTO" --group equities/world   # 20 000 €
finador asset buy PE500.PA 250 @40  --account "CTO" --group equities/us      # 10 000 €

# OPTIONAL - the cash side, only if you want to see idle / uninvested balances.
# Cash is declarative: a buy never spends it, so say so yourself, in any order.
finador cash withdraw "Livret A" 30000     # leaves the savings account
finador cash deposit  "CTO"      30000     # lands on the broker
finador cash withdraw "CTO"      30000     # ...and the buys above consumed it
# Don't `cash set` to empty an account: a 30k→0 drop would be booked as a −30 000 € loss.
# A money-market fund: treat as cash (above), or as a real holding (`asset sell` it) to capture its yield.
```

Simplest of all: don't declare cash on the accounts you trade in. A securities
envelope with no cash record shows only its positions, its buys carry the flows,
and there is never a second line to remember.

On the **web and mobile**, the same move is: add the two buy transactions from the
*Transactions* screen; the cash entries are equally optional.

### Switch one holding for another (arbitrage, same account)

Same account = a `sell` then a `buy`. No cash step needed (both legs are in the envelope).

```sh
finador asset sell CW8.PA 3 @100 --account "CTO"   # 3 out → 300 €
finador asset buy  AAPL   2 @150 --account "CTO"   # 2 in → 300 €; neutral for perf (a swap, not money in/out)
finador asset fee  CW8.PA 1.50  --account "CTO"    # any trading cost - this one DOES weigh on performance
# the sell trims CW8.PA's basis proportionally; the buy sets AAPL's basis, tracked from there.
# a sell does NOT credit the proceeds as cash: if you keep them idle rather than reinvest,
# say so with `finador cash deposit "CTO" 300` - two independent statements, as always.
```

### Buy a real-estate property

A property is valued by dated `asset set` statements. The first estimate sets
the acquisition basis unless the ledger already records a paid purchase on or
before that date. In that case the property is carried at cost until its first
estimate, and the recorded cost supplies the basis. Later estimates update the gain used for latent tax.
The performance series treats each change in declared value as an external flow.

```sh
finador account add "Patrimoine immo" --tax gains:36.2%   # --tax = your regime (private gain 19% + 17.2% social; vs pro/BIC)
finador asset add "Appart Lyon" --kind property --group realestate

finador asset set "Appart Lyon" 250000 --account "Patrimoine immo" --at 2022-06-01  # acquisition basis = price + works + notaire fees
finador asset set "Appart Lyon" 270000 --at 2024-01-01                              # revaluation increases the latent gain (the account is inferred)
```

A buy-renovate-resell (*marchand de biens*-style flip) records **identically** - only the
tax regime differs:

```sh
finador asset add "Maison à rénover" --kind property --alias renov --group immo
finador asset set renov 280000 --account "Patrimoine immo" --at 2025-02-12   # purchase + works = basis
finador asset set renov 350000 --at 2026-06-01                               # current value → +70 000 € gain
finador asset set renov 0 --at 2026-09-15                                    # sold → close the position
finador cash set "Compte courant" 350000 --at 2026-10-02                     # proceeds when they land
```

### Sell a property (cash decoupled - the real-life flow)

In real life the sale and the money landing on your bank account happen weeks apart,
often on a different account. finador models exactly that: close the position when
it's sold, record the cash when it actually arrives.

```sh
finador asset set "Appart Lyon" 0 --at 2025-09-15        # position closed at the sale

# weeks later, when the proceeds land on the real account:
finador cash set "Compte Épargne" 120000 --at 2025-11-02   # or: cash deposit, if you track that account's flows
```

**Honest note:** between those two dates your net worth reflects the money *in
transit* - the property already at 0, the cash not yet recorded. That gap is real,
not a bug: it's the time your money spent at the notary. History is **not** deleted -
the property's whole valuation trail stays in the ledger.

### Cash

```sh
finador cash set "Livret A" 15000 --at 2026-06-01    # declare an observed balance
finador tx rm <id-prefix>                            # remove an erroneous declaration (id from `tx list`)
finador cash set "Livret A" 0                         # "no more cash" - declares an empty balance
```

Use `cash deposit "Livret A" 500` (not `set`) when you actually *added* €500 from
outside - that's a contribution, neutral for performance, while a `set` 500 higher
than the last balance would be counted as a gain.

Same reasoning when a balance *drops* because you invested it: a buy never spends
declared cash, so record the drop with `cash withdraw`, not `cash set`. `cash set`
warns when the account has traded since its last statement, precisely because the
gap it closes would otherwise land in your performance.

### Securities

```sh
finador asset buy CW8 20 @450 --account "PEA Zephyr"   # 20 shares at 450 each
finador asset sell CW8 5 @520                            # sell 5 at 520
finador asset dividend CW8 42.50                         # a dividend received
finador asset fee CW8 9.90                               # a broker fee
```

`@450` is a unit price (total = qty × price); a bare number is the total. The date
defaults to today; add it as a positional `2024-01-20` if needed. If `--account` is
omitted, finador reuses the asset's last account (or the only account / the
`default-account` config).

### Correct the past

Everything is replayed from the ledger, so any past line can be edited or deleted
and every figure recomputes instantly.

```sh
finador tx list --account "PEA Zephyr"             # find the line; copy a unique id prefix
finador tx edit <id-prefix> --qty 100 --total 4567.80  # only the flags you pass change
finador tx rm <id-prefix>                            # delete a line entirely
```

Ids resolve by **unique prefix**, like short git SHAs (`tx edit 8x3k …`). A
correction appends a small record rather than rewriting the file - friendly to
git-synced storage. `finador compact` rewrites a minimal journal dropping the
superseded records; rarely needed.

### Reconcile two machines

If you record on two machines and they drift apart, fold one copy back into the
other:

```sh
finador merge ../laptop2/finador.fin
```

It expects **copies of the same ledger** (same passphrase, same file id) and
refuses to merge unrelated files. Random per-entry ids make this lossless:
additions, deletions and edits of distinct entries union with no loss; when both
copies edited the *same* entry, the **last edit wins by timestamp**; a true tie
(same entry, same instant, different values) prompts you to choose. The merged
ledger is re-sealed in place; the previous file is kept as `.bak`.

## Concepts

**The file is the database.** Everything - accounts, assets, the transaction
ledger, the quote cache - lives in one encrypted `.fin` file (default
`~/.local/share/finador/finador.fin`, override with `--db` or `FINADOR_DB`). Copying that file *is*
your backup. All derived state (positions, cost bases, series) is recomputed by
replaying the ledger, so transactions can always be edited or deleted safely.

**Accounts are tax envelopes.** `--tax gains:18.6%` taxes
`max(0, value − basis)`, the basis being `asset buy − asset sell + asset fee`
plus whatever cash the account declares (cash is never a gain, so it cancels
out). A narrowed view (`--asset`, `--exclude`) falls back on a per-position
estimate whose basis is `buy − sell` only (average cost): fold a trading
commission into the trade's total, as the IBKR importer does, so both agree.
A withholding tax, which the importer books as an `asset fee`, raises the
envelope basis too: the latent tax is slightly underestimated.
`--tax value:20%` taxes the whole value. `--tax none` (default) taxes nothing. Estimated tax shows up in `value`, on net curves and on the web.
Cash that *earns* (a fonds euros, a yielding balance) should be modelled as an
asset rather than declared cash, otherwise its gain is never taxed.

**French rates, 2026 (the numbers used in the examples).** The LFSS 2026 (loi
n° 2025-1403 of 30 December 2025, art. 12) raised the CSG on capital income
from 9.2 % to 10.6 %, so the social levies went from 17.2 % to **18.6 %** and
the flat tax (PFU) from 30 % to **31.4 %**. At 18.6 % of social levies: CTO,
dividends, interest, securities gains, crypto, PEA, PEE, LMNP. Explicitly left
at **17.2 %**: assurance-vie and capitalisation contracts, bare rental income
and SCPI, private real-estate capital gains (so 19 % + 17.2 % = **36.2 %**),
PEL/CEL/PEP. A mature assurance-vie (over 8 years, under 150 k of premiums) is
7.5 % + 17.2 % = **24.7 %**. These are defaults for the examples, not advice:
set each account's rule to your own situation.

**Cash is declarative.** An account's cash balance is what you declared with
`cash deposit`, `cash withdraw` and `cash set`, and nothing else. Buys, sells,
dividends and fees never move it: recording a purchase and recording the cash
that funded it are two independent statements, in any order.

```sh
finador cash withdraw "Livret A" 30000    # the pocket shrinks
finador asset buy CW8.PA 60 @500          # the purchase - unrelated to the line above
```

Forgetting the cash line is benign: the snapshot overstates that cash until you
record it, and the day of the purchase stays neutral for performance. It is not
free, though - a balance that no longer exists dilutes the account's measured
returns the same way idle cash really would.

**`cash deposit` ≠ `cash set`.** `cash deposit`/`cash withdraw` say *the pocket
grew or shrank* - a contribution, a transfer, sale proceeds, or the cash a
purchase consumed. They feed the tax basis and the performance flows, and are
neutral for performance. `cash set` records an *observed balance*, and the gap
between two statements counts as performance - that's how savings-account
interest is captured. So use `withdraw` for what you spent and `set` for what an
account earned; `cash set` warns when the account has traded since its last
statement, because the gap would then be booked as a gain or a loss you never
made. The first statement of an account or property is an *acquisition* (an
external flow), not performance.

**Asset references.** Anywhere an asset is expected you may use its id, ticker,
ISIN, any alias, or its full name - case-insensitive. If every exact match fails,
a **unique prefix** wins: `finador value cw8` finds `cw8-pa`. An ambiguous prefix
fails and lists the candidates. The same applies to account names.

**Groups are paths.** `--group equities/us/tech` builds a hierarchy; every command
accepts a group prefix as scope and aggregates the subtree.

**Scopes are uniform.** `value`, `perf` and `chart` all take the same optional
scope argument: nothing (whole portfolio), a group or group prefix
(`equities/us`), an account (`"PEA Zephyr"` or `pea`), or an asset (`cw8`).
Resolution order on a free reference: group first, then account, then asset.
`perf` and `value` also accept `--label <name>` to restrict the scope to
positions carrying that label (cannot be combined with a positional scope argument).

`--account <ref>` says *envelope, and only an envelope*, where a free reference
could be read as a group or an asset:

```sh
finador value --account pea                  # the envelope, never the group named "pea"
finador value --account pea equities/world   # intersection: that group, inside that envelope
finador value --account pea --label retraite # intersection: that label, inside that envelope
finador value --account cw8                  # error: cw8 is an asset, no silent fallback
finador value --account pea "CTO Meridia"    # error: two envelopes is not a scope
```

## Command reference

Plural spellings are the same commands and the same flags: `finador perfs`,
`finador accounts list`, `finador value --assets cw8` all work.

Global flags, valid on every command:

```
--db <path>      encrypted data file - naming one forces local mode
                 (default: the GitHub working copy in remote mode, otherwise
                 ~/.local/share/finador/finador.fin, or $FINADOR_DB)
--offline        never touch the network; work from the quote cache
--no-keychain    do not store the password in the macOS Keychain
--no-color       disable ANSI colors (also honored: $NO_COLOR)
```

Where finador keeps things (the same layout on macOS and Linux):

```
~/.local/share/finador/finador.fin   # the ledger        ($XDG_DATA_HOME, $FINADOR_DATA_DIR)
~/.config/finador/config.json        # remote settings   ($XDG_CONFIG_HOME, $FINADOR_CONFIG_DIR)
~/.cache/finador/                    # quote cache and GitHub working copy
                                     #                   ($XDG_CACHE_HOME, $FINADOR_CACHE_DIR)

# Upgrading from a version that used ~/.finador.fin (or ~/Library on macOS)?
# finador moves them here on its next run and says so - by rename, never a copy.
# The wallet password is then asked once more: the Keychain entry is keyed by path.
```

### Setup and accounts

```sh
finador init                          # create the file; password asked twice
finador account add <name> [--tax none|gains:N%|value:N%] [--ccy EUR] [--alias a]...
finador account list
```

Account names are free-form (`"CTO Meridia"`); use `--alias` to add short names
that resolve everywhere.

### Assets

```sh
finador asset add <ticker|name> [--kind security|property] [--name n]
                  [--isin LU…] [--alias a]... [--ccy EUR] [--group path]
finador asset edit <asset> [--name n] [--ticker t] [--isin i] [--group g] [--ccy c]
                   [--add-alias a]... [--rm-alias a]... [--withholding 15%]
finador asset set <asset> <value> [--at YYYY-MM-DD] [--account acc] [--ccy c] [--note n]
finador asset list
finador asset rm <asset>              # refused while transactions reference it
```

For a `security`, the argument is the Yahoo ticker; unless `--offline`, finador
resolves it (canonical symbol, full name, quote currency) through Yahoo search.
For a `property`, the argument is just a name. `asset set` records a dated
valuation statement: it is how properties - and securities that Yahoo doesn't
quote (unlisted funds, private equity) - get their value. When an asset has both
market quotes and statements, quotes win.

### Recording activity

```sh
finador asset buy     <asset> <qty> [@unit-price|total] [date] [--account acc] [--ccy c] [--note n]
finador asset sell    <asset> <qty> [@unit-price|total] [date] [--account acc] [--ccy c] [--note n]
finador asset dividend <asset> <amount> [date] [--account acc] [--ccy c] [--note n]
finador asset fee     <asset> <amount> [date] [--account acc] [--ccy c] [--note n]
finador cash deposit  <account> <amount> [date] [--ccy c] [--note n]
finador cash withdraw <account> <amount> [date] [--ccy c] [--note n]
finador cash fee      <account> <amount> [date] [--ccy c] [--note n]   # charged to the account, on no security
finador cash set      <account> <balance> [--at YYYY-MM-DD] [--ccy c] [--note n]
```

Price syntax: `@550` is a unit price (total = qty × 550); a bare `5500` is the
total; the date defaults to today; the order of the optional arguments is free.
A negative quantity on `asset buy` records a sell, but the shell flag parser needs a
`--` first: `finador asset buy -- cw8 -2 @577`.

If `--account` is omitted, finador picks, in order: the account of the asset's
latest transaction, the `default-account` config key, or the only account if there
is exactly one.

### The ledger

```sh
finador tx list [--account a] [--asset x] [--kind buy|sell|deposit|withdraw|dividend|fee|statement]
finador tx edit <id> [--date d] [--account a] [--asset x] [--kind k] [--qty q] [--total t] [--note n]
finador tx rm <id>
```

Only the flags you pass change; everything else is preserved. Since all derived
state is replayed from the ledger, editing history is always safe - values, bases
and performance recompute instantly.

### Valuation: `value`

```sh
finador value [scope] [--account ref] [--at YYYY-MM-DD] [--ccy USD] [--gross]
              [--by group|account] [--asset refs]... [--exclude refs]... [--what-if asset=price]...
              [--extended]
finador value --tree       # envelope-grouped tree, gross & net per holding
finador value pea --tree   # same, scoped (envelope, group or label)

finador value --extended   # count tonight's after-hours prints
# portfolio - 2026-09-10 (extended hours)
# LINE     VALUE
# actions  6000.00 EUR
# TOTAL    6000.00 EUR
# ≈ AAPL: post 22:31 CEST, 231.40 USD (off-hours print, not a close)
```

- By default `value` shows gross, estimated tax and net; `--gross` shows the gross value only.
- `--tree` renders the envelope-grouped holdings tree instead of the flat table
  (the same output as `export --tree`, honoring scope, `--label`, `--exclude`
  and `--at`).
- `--asset cw8` keeps only that holding, across every envelope; `--asset cw8,aapl`
  keeps both and compounds them into one figure. Cash is left out (it is not an
  asset), and the filter narrows a `[scope]` rather than replacing it:
  `finador value "PEA Zephyr" --asset cw8` is one position inside one envelope.
  It works the same on `perf`, `chart` and `export`.
- **A narrowed scope reports the tax per position, and says so.** An envelope's
  latent tax is tax on `max(0, value - what you put in)`, a property of the
  WHOLE envelope; `--asset` and `--exclude` remove positions from the value and
  nothing from what you put in, so the envelope rule cannot apply. Such a view
  falls back on the per-position estimate - the same one a group or an asset
  scope has always shown - under the note `estimated tax is per position: …`.
- `--account "PEA Zephyr"` scopes to one envelope explicitly, cash included; with
  a group `[scope]` it is their intersection (`--account pea equities` values that
  group inside that envelope, cash left out). Same flag on `perf`, `chart` and `export`.
- `--at` values the portfolio at any past date (quotes are forward-filled).
- `--by account` breaks lines down by envelope (cash included) instead of group.
- `--what-if cw8=600 --what-if country=520000` revalues with throwaway price
  hypotheses (in the asset's quote currency; a property override replaces its
  whole estimate), prints `what-if:` markers and a final
  `vs actual: gross … · net …` delta. Nothing is ever stored.
- `--extended` counts a venue's pre-market and after-hours prints: the total is
  the pre-market or post-close one, each such instrument is named with its
  session and its instant (in your local zone), and the header says
  `(extended hours)` - but only when an off-hours print really is in the
  figures. Such a print is thinner than a close, so it is **shown, never
  stored**: nothing reaches the quote cache and the next plain `value` is back
  to the last real close. Only today can be valued that way (`--at` ignores the
  flag), a European line usually has nothing to offer off-hours, and
  `config set extended-hours true` makes it the default. Off by default.
- A fund priced once a day and published with a lag (an employee-savings fund)
  is **estimated** past its last published price: that price carried by a
  listed proxy's move since (the proxy closes converted into the fund's
  currency; anchored on the proxy's OPEN of the NAV's day for a fund valued at
  the opening). `value`, `--tree`, `export`, `perf`, `chart` and the web all
  read it, and every figure that does names it:

  ```sh
  finador value
  # ≈ ERES_DATADOG: estimate for 2026-10-02, 255.66 EUR (NAV of 2026-09-30 carried by DDOG, no published price yet)
  finador --offline value   # same figure: computed from the cache, no network
  ```

  The quote cache holds the raw inputs only (published NAVs, the proxy's
  closes and opening prints, FX); the estimate is recomputed at every read and
  stored nowhere, so the NAV replaces it as soon as a refresh brings it in.
  No opt-in: an estimate needs none.
- A quote cache written by an older version can still hold estimates recorded
  as closes, and nothing tells them apart after the fact. The remedy is manual
  and cheap: `rm ~/.cache/finador/*.cache`, then `finador refresh`, which
  refetches published history only. The ledger is untouched - it has never
  carried a quote.
- Lines marked `≈` are approximations: stale quotes (older than 5 days), assets
  valued from statements, estimates, off-hours prints, or failed currency
  conversions.

### Performance: `perf`

```sh
finador perf [scope] [--account ref] [--to YYYY-MM-DD] [--from YYYY-MM-DD] [--ccy c]
             [--asset refs]... [--exclude refs]...
finador perf --tree        # per-envelope tree: gross/net value, 1d/3d/7d/1m/3m/ytd/1y returns
finador perf pea --tree    # same, scoped to one envelope, group or label
```

Prints a period table - `1d 7d 1m 3m ytd 1y prev-yr inception` (plus a `window`
row when `--from` is given) - with two complementary measures. Each window is
measured against the close of its first day (`ytd` from Dec 31), and months count
on the calendar, clamped to the end of a shorter month as a spreadsheet's EDATE
does: on March 31, `1m` starts on February 28.

- **TWR** chains daily returns with external flows neutralized: the real growth
  percentage of what you hold, comparable across scopes and to any index. It is
  the same figure Yahoo Finance shows for a price, extended to a portfolio.
  Money coming in counts from the start of its day (it earns that day); money
  going out, a sale above all, leaves at the day's close, so a line sold on a
  down day still shows that day's move and never a -100 %.
- **GAIN** is the money made or lost over the window, *net of contributions* - the
  value change your deposits and onboarding declarations don't explain. Declaring
  "I hold 1000 € of X" is not a 1000 € gain; only what it earns afterwards counts.

Periods that predate the scope's first holding are omitted (a fresh portfolio has no
"1y", nor does a line bought last month in an old ledger: its track record, and
`tracking since`, start with that buy), and a longer window that would just repeat a shorter one (nothing moved in
between: same TWR, same gain to the cent) is omitted too - the `inception` row
always shows the real, full span.

Below the table: `tracking since <date> (N d)`, then the annualized figures, each
gated by how much history backs it - **vol, Sharpe, Sortino** appear from ~90 days,
**CAGR** only from a full year (annualizing a few weeks compounds noise into
nonsense). Max drawdown shows whenever there's a dip, measured on the
flow-neutral growth (the TWR day by day): a withdrawal or a sale lowers the value
but is never a drawdown. Risk-free rate comes from
`config set risk-free 2.4%`; `--to` moves the evaluation date (periods are relative
to it), which makes output reproducible in scripts.

A holding declared at its *average cost* (the onboarding recipe) enters the
performance series at its **market value** on the day you record it, not at cost -
so the latent gain you built up before tracking isn't mistaken for a one-day spike.
Likewise, a property (or any hand-valued holding) is priced by *declaration*, not a
market: each `asset set` re-bases its value as an adjustment, so entering an old
acquisition price and today's value never books years of appreciation as a single
day's return.

`--tree` swaps the period table for the envelope-grouped holdings tree: one line
per envelope and per position, with the after-tax net value and the 1d/3d/7d/1m/3m/ytd/1y
returns of that line's own series (flows neutralized, like everywhere else). A
dash means the line's history does not cover the window; cash lines leave the
returns to their envelope row.

### Charts: `chart`

```sh
finador chart [scope] [--account ref] [--net] [--from d] [--to d] [--ccy c]
              [--asset refs]... [--width 70] [--height 12] [--exclude refs]...
```

Renders the daily value curve as braille in the terminal, `--net` for the
after-tax curve.

### Export: `export`

```sh
finador export [scope] [--account ref] [--at YYYY-MM-DD] [--ccy USD] [--label l]
               [--asset refs] [--exclude refs] > assets.csv
finador export pea > pea.csv     # scoped: an envelope, a group or a label
finador export pea --tree        # envelope-grouped text (see `value --tree`)
finador export --script > dump.sh  # replayable finador commands (rebuild recipe)
sh dump.sh rebuilt.fin             # rebuilds into a NEW file, never the one dumped
```

`--script` dumps the whole book as a shell script of finador commands that
rebuilds it (accounts, assets, config, every transaction, labels): a readable,
diffable rebuild recipe. Its one argument is the file to create: every command
writes there (`--db`), runs offline (the dumped names, tickers and currencies are kept as they are), `init` refuses an existing file, and the script stops at
the first error. Names and notes are single-quoted, never interpreted. Entry ids
are regenerated on replay, so the copy is a new lineage - the encrypted file
itself remains the real backup.

Writes a CSV to stdout, one row per holding (securities, properties AND cash):
`kind,ticker,name,isin,gross,net,currency,note`, each valued (gross and after estimated latent
tax) like `value`, in the display currency; `note` labels a price that is an
estimate (a lagged fund carried by its proxy), empty otherwise. The web app serves the same file from the **export CSV** link at the bottom of
the assets tab (`GET /assets.csv`).

### Quotes: `refresh` and `--offline`

```sh
finador refresh        # force-refresh quotes, FX and dividends from Yahoo
# 12 series refreshed, 11 quotes
#   stale: EXS1: close of 2026-08-06, no live quote    ← a NAV, not a live price
```

Two passes back every figure. The **daily** one owns history and dividends and
runs once a day per series. The **spot** one is a single batched call for the
live price of everything you hold, and is what makes a running session show up:
`value`, `perf` and `chart` run it when the last one is over 30 minutes old,
`finador refresh` always runs it, and `finador serve` runs it every 2 minutes
plus on any page older than that.

Both passes read the **regular** session. `finador value --extended` is the one
opt-in that also accepts a pre-market or after-hours print, for display only.

`refresh` is also the command that answers "is this price current?" - it lists
every instrument whose price is a past close rather than a live quote, which is
normal for a fund NAV and a problem for a listed share. Network failures degrade
to warnings and the cache keeps working; `--offline` skips all of it. The quote
cache lives in an **encrypted local sidecar** (your ticker list is sensitive
metadata), never in the ledger file itself - it is regenerable and stays out of
the synced history.

### Atypical assets (funds by ISIN)

Yahoo Finance is the primary quote source (ticker-based). When Yahoo doesn't cover an asset, finador automatically falls back - **by ISIN** - to two additional providers on every `finador refresh`:

1. **Financial Times** (`markets.ft.com`) - covers a wide range of European funds (SICAV/OPCVM).
2. **Morningstar via Boursorama** - resolves the ISIN to a Morningstar `0P…` id through Boursorama's fund search, then fetches the daily NAV from `tools.morningstar.fr`.

The chain is: **Yahoo → FT → Morningstar**. The first provider that returns data wins; a provider that can't find the asset signals `ErrNotCovered` and the chain falls through transparently.

**Typical usage - a French/Luxembourg fund:**

```sh
finador asset add "Convex AM Europe Small" --isin LU1111111111
finador refresh    # priced via FT or Morningstar automatically
```

**Honest limitation - French employee-savings funds (FCPE/PEE).** Funds distributed through employer plans (an FCPE share class) are identified by an internal AMF code that is _not_ a real ISIN and is not listed on any public quote source. No provider in the chain covers them. Value them manually:

```sh
finador asset set "FCPE Halcyon Équilibre" 4250.00 --account "PEE Halcyon"
```

All three providers are implemented with no extra dependency - stdlib HTTP and `regexp` only.

### Web: `serve`

```sh
finador serve [--addr 127.0.0.1:8451]
```

Unlocks the file in the terminal, then serves the whole app - dashboard with
allocation trees (by group / by account), an allocation donut at the bottom of
the overview showing top-level group weights and cash with a muted palette and
an HTML legend, an **assets tab** showing every holding on one dense row with
1W/1M/1Y sparklines and gross/net amounts (with an **export CSV** download),
drill-down scope pages with curves and performance (charts default to full
history, with quiet 1m/3m/1y range links), transaction entry/edit/delete
(the edit page also renames the entry's asset everywhere, by its stable ID),
CSV import, quote refresh.
No web authentication: keep it on 127.0.0.1 (a loud warning is printed
otherwise). A POST from another site is refused (`Sec-Fetch-Site` / `Origin`),
and on a loopback address so is any request whose `Host` is not a loopback
name (DNS rebinding).

### Settings: `config` and `lock`

```sh
finador config set <key> <value>
finador config get              # paths first, then every setting and its default
# ledger: /home/you/.local/share/finador/finador.fin
# config: /home/you/.config/finador/config.json   (source = local)
currency        = EUR  # default
default-account =      # unset
keychain-ttl    = 12h  # default
risk-free       = 2.5%
made-up         = x    # unknown

finador config get keychain-ttl # one raw value, defaults included, for scripts
finador lock                    # purge cached passwords from the Keychain
```

| Key | Effect | Example |
|---|---|---|
| `currency` | default display currency | `EUR` |
| `risk-free` | annual risk-free rate for Sharpe/Sortino | `2.4%` |
| `keychain-ttl` | how long a typed password is cached, per terminal | `8h` |
| `default-account` | account used when `--account` is omitted | `pea-zephyr` |
| `extended-hours` | `value` counts pre/post-market prints by default | `true` |

### Remote sync: `remote` and `sync`

Keep the encrypted ledger in a private GitHub repo (full walkthrough in
[*Use a private GitHub repo*](#use-a-private-github-repo-optional)). Local file mode stays the
default; these commands are only for GitHub mode.

```sh
finador remote set <owner>/<repo> [--path finador.fin] [--branch master]  # switch to GitHub mode
finador remote login                                                       # store the token (Keychain)
finador remote adopt                                                       # upload an existing local ledger (migration)
finador remote show                                                        # mode, repo, sync state (never the token)
finador remote off                                                         # back to local file mode
finador sync                                                               # force pull, push pending changes
```

| Command | What it does |
|---|---|
| `remote set <owner>/<repo>` | Writes `~/.config/finador/config.json` with `source: github`. `--path` (default `finador.fin`) is the file's path inside the repo; `--branch` (default **`master`** - pass `--branch main` if that's your repo's default branch, finador doesn't auto-detect it). |
| `remote login` | Prompts for the fine-grained PAT, stores it in the macOS Keychain (re-run to rotate), and **verifies it can reach the repo** (a bad/expired token is reported now, not at the next sync). `GITHUB_TOKEN` overrides it. |
| `remote adopt` | Uploads an existing local `.fin` (`--from`, default `~/.local/share/finador/finador.fin`) to the remote as-is - a one-time migration. Refuses to overwrite an existing remote file unless `--force`. |
| `remote show` | Prints the active mode, the repo/path/branch and the sync state (last pull, unpushed changes). Never prints the token. |
| `remote off` | Sets `source: local` - commands use `~/.local/share/finador/finador.fin` again. |
| `sync` | Forces a pull now (don't wait the hourly refresh) and pushes pending offline changes, reconciling via `merge` if the remote moved. |

**Config file** `~/.config/finador/config.json` (plain JSON, hand-editable):
```json
{
  "source": "github",
  "github": { "owner": "you", "repo": "finador-data", "path": "finador.fin", "branch": "master" },
  "readPullAfter": "1h"
}
```
`source: "local"` (or a missing file) uses the local default. `readPullAfter` is how stale the
local copy may be before a read pulls (default `1h`). `finador --db <path>` or `FINADOR_DB` forces
local mode for a single invocation, whatever the config says.

**Behaviour & errors**
- Each remote branch has its own working copy and pending edits. An existing
  checkout from an older version keeps its path on the previously configured branch.
- **Reads** use the local working copy, pulling from GitHub only when it's older than
  `readPullAfter`. **Writes** always pull first, then push - **one commit per save**.
- **Offline:** reads use the local copy; a write succeeds locally, is marked pending, and is
  pushed on the next online command or `sync` - never lost.
- **Concurrent change** (another machine pushed): the push is reconciled automatically (union +
  last-writer-wins by timestamp); a genuine same-field/same-instant clash prompts you to choose.
- **Bad/missing token** → `github authentication failed` (run `finador remote login`) - reported
  distinctly from being offline.
- Above 1 MB the GitHub Contents API returns a file's metadata alone; `finador` then reads the
  ledger from its Git blob, by the exact SHA it was listed with. The ledger (market cache
  excluded) normally stays well under it. `finador lock` forgets both cached passwords and the
  GitHub token.
- **Already have a local file?** `init` starts fresh and `sync` only pulls an existing remote -
  neither imports a pre-existing `~/.local/share/finador/finador.fin`. Migrate it with **`finador remote adopt`**,
  which uploads the encrypted file as-is (no password needed) and installs it as the working
  copy.
- **The file's name in the repo** is `finador.fin` by default; name it whatever you like with
  `--path my-wallet.fin`. The one rule: the config `--path` must match the actual file name in
  the repo, or finador won't find it (the usual first-time snag).
- **No file found at the remote?** Reads and `sync` report it and show the path/branch they
  looked at - a wrong `--path` or `--branch` (finador defaults to `master`) is the usual cause;
  check `finador remote show`. For a genuinely new repo, run `init` or `remote adopt`.

## Import

```sh
finador import transactions.csv                       # generic CSV (the default)
finador import --format ibkr --account "CTO Meridia" \
    ActivityStatement.csv                             # Interactive Brokers
```

### Generic CSV

Columns are matched by header, in any order:

```csv
date,kind,account,asset,quantity,price,amount,currency,group,note
2026-01-15,buy,PEA Zephyr,CW8.PA,10,550,,EUR,equities/world,first buy
2026-01-20,deposit,PEA Zephyr,,,,5000,EUR,,
2026-02-01,statement,Savings,,,,12000,EUR,,
2026-03-10,dividend,CTO Meridia,AAPL,,,7.50,USD,,net of withholding
2026-03-12,fee,CTO Meridia,,,,1.20,USD,,broker fee
```

- `kind` ∈ `buy, sell, deposit, withdraw, dividend, fee, statement`.
- Give the total in `amount`, or give a unit `price` and a nonzero `quantity` to calculate the total.
- Accounts must be declared first (`account add`): an unknown one fails the
  import. Unknown assets are created on the fly (as securities with the
  reference as ticker).
- A `buy` or `sell` names its `asset` and a `quantity`; a `dividend` its `asset`.
- A security valuation statement needs a positive closing quantity on its date.
  A buy elsewhere in the same CSV counts even if its row follows the statement.
- **Idempotent**: every row is fingerprinted; re-importing the same file adds
  nothing. Two genuinely identical same-day rows must differ by their `note`.
  Rows you later edit with `tx edit` keep their fingerprint and stay skipped.
- An error on any line aborts the whole import; nothing is written.

### Interactive Brokers activity statements

Export from **Reports > Statements > Activity**, format **CSV**, then:

```sh
finador import --format ibkr --account "CTO Meridia" ActivityStatement.csv
# 12 imported, 0 skipped (duplicates)
# not imported: Corporate Actions (1), Fees (2), Interest (1), Trades: Forex (3)
# corporate actions (not mapped - check the quantities of these securities):
#   line 58: 2026-03-02 VT qty 1,800 VT(US9220427424) Split 4 for 1 (VT, …)

finador import --format ibkr --account "CTO Meridia" ActivityStatement.csv
# 0 imported, 12 skipped (duplicates)      <- replaying a statement is free
```

- `--account` is **required**: a statement covers one IBKR account and says
  nothing about which envelope of yours it belongs to.
- What is read: `Trades` (stocks), `Dividends`, `Withholding Tax`,
  `Deposits & Withdrawals`. Everything else is left out - and the sections
  that carry real money (`Fees`, `Interest`, `Corporate Actions`, forex and
  derivatives trades) are **counted and named** rather than approximated.
- **Corporate actions are listed one by one**, with their date, their security
  and the broker's own words. They are not mapped: a split, a merger or a
  spin-off moves the *quantity* of a position, and the ledger has no record
  for that - so restating it is a hand correction, and you need to know which
  line to correct. See *Splits and other corporate actions* below.
- **Commissions are folded into the trade**: a buy costs proceeds plus
  commission, a sell brings in proceeds minus commission. That is what keeps
  a position's cost basis - and so its taxable gain - right.
- Withholding tax becomes a `fee` on the taxed security, next to the gross
  dividend. Tax withheld on cash interest names no security: like the
  interest itself, it is counted under "not imported".
- Securities are matched by **ISIN first**, then by an exact book reference
  for the broker symbol (including an alias). A conflicting ISIN stops the import. Symbols your book
  does not declare abort the import, listed by name, so you can
  `finador asset add` them with the right currency and group;
  `--create-missing` declares them for you instead (name, ticker, ISIN and
  currency taken from the statement, no group).
- **Idempotent**: every line carries IBKR's own trade id when the statement
  has one, else a content fingerprint - re-importing adds nothing, and lines
  you later correct with `tx edit` stay skipped.
- Dates must be the **ISO** ones IBKR exports by default (`2026-01-15`); a
  statement configured for `01/15/2026` is refused rather than guessed.

### Lines you had already entered by hand

That fingerprint is what makes a replay free - and a transaction you typed
yourself carries none, so without help the statement would book your trades a
second time. Three flags, and one habit: **`--dry-run` first**.

```sh
finador import --format ibkr --account "CTO Meridia" --dry-run ActivityStatement.csv
# 1 imported, 0 skipped (duplicates), 1 matched (manual entries) (dry run: nothing written)
# line 24: 2026-01-20 buy CW8 20 9007 EUR matches manual entry 06g8rqdztqe8yh31x9raf3g

finador import --format ibkr --account "CTO Meridia" --since 2026-01-01 \
    --reconcile ActivityStatement.csv        # adopt what you typed, import the rest
# 1 imported, 0 skipped (duplicates), 1 adopted (manual entries), 37 before --since
# line 24: 2026-01-20 buy CW8 20 9007 EUR adopted manual entry 06g8rqdztqe8yh31x9raf3g
```

- **`--since YYYY-MM-DD`** ignores the lines dated before that day - the years
  already booked - counted apart as `before --since`. It applies before
  everything else, so an old line never fails the import over a security you
  no longer declare.
- **The guard is on by default**: a line a hand-entered transaction already
  records is *not* imported, and the report names that transaction. The match
  is deliberately narrow - same account, same kind, same day, same asset (none
  on both sides for pure cash), amount within **0.5 %** (a commission folded
  into a trade, a fee rounded to the cent), plus the exact same **quantity** on
  a buy or a sell. A transaction that already carries another broker's
  fingerprint is never a match: it is a different event.
- **`--reconcile`** goes further: instead of skipping the line, it *adopts*
  your transaction, which takes the statement's fingerprint and **nothing
  else** - date, quantity, amount and note stay exactly as you typed them.
  From then on the statement is idempotent, so this is the flag that ends the
  problem for good rather than working around it every month.
- **Two candidates for one line** are reported as `ambiguous: <id>, <id>` and
  nothing is imported nor adopted: only you know which is which. Sort the
  ledger out (`tx list`, `tx rm`), then re-run.
- **`--no-guard`** imports every line regardless, duplicates included - the way
  back when a match is wrong.
- **`--dry-run`** works on both formats: it reads the whole file, reports
  exactly what the real run would do, and writes nothing.

### Splits and other corporate actions

A share split changes two things at once: the price and the number of shares
you hold. Quote sources restate their **whole history** the day it happens - a
4:1 split makes every past close a quarter of what it was - while your ledger
still holds the old quantity, so the position reads at a quarter of reality
until you say otherwise.

`finador refresh` notices the restatement, rebuilds the series from its deep
floor, and when the measured factor matches a plain split ratio it names it and
hands you the commands:

```sh
finador refresh
# warning: ZBF: history restated by the source on 2026-05-18 (split or
#          redenomination) - series rebuilt from 2016-09-20; check the ledger quantities
# warning: ZBF: the factor is 4, a 4:1 split - the ledger still holds the
#          pre-split quantities of Zephyr Bond Fund; restate them with:
# to record it in the ledger:
#     finador tx edit 06gbtw... --qty 40   # buy 40 of Zephyr Bond Fund on 2026-05-15, was 10
#     finador tx edit 06gbtw... --qty 20   # buy 20 of Zephyr Bond Fund on 2026-05-16, was 5
```

- Editing the **quantities** and leaving the **amounts** alone is the faithful
  correction: the cost basis does not move, and the implied unit price is
  divided by the same number as the series. Do not record a split as a sell
  followed by a buy - both would be external flows at market value, and the TWR
  would read a contribution that never happened.
- An edit keeps its import fingerprint, so a statement you replay afterwards
  still adds nothing.
- A restatement that matches **no** simple ratio (a currency redenomination, a
  class merge, a provider rewriting a stretch of closes) is reported as such
  and claims no split: nothing is known to be wrong with your quantities.

## Advanced usage

**Scripting.** Set `FINADOR_PASSWORD` to skip the prompt (less secure - prefer the
Keychain interactively), `FINADOR_DB` for the file path. Output is plain
tab-aligned text, colors disappear automatically when piping. All errors exit 1
with a single-line `finador: …` message.

```sh
FINADOR_PASSWORD=… finador --db work.fin value --ccy USD | grep TOTAL
```

**Multi-currency.** Each account and asset has its own currency; ledger amounts
keep theirs. Conversions cross through USD with daily Yahoo FX, *at each flow's
own date* for bases and *at the valuation date* for values. Display anything in
any currency with `--ccy` - the needed FX series is fetched on demand.

**Dividends.** Listed assets get their dividends automatically from Yahoo
(quantity held at the close before the ex-date × gross amount: a share bought
on the ex-date comes without the coupon, one sold that day keeps it). Like every income, a dividend
*leaves the pocket*: it is neutralised as an external flow, so the ex-date price
drop is not read as a loss, but the income is not credited anywhere either -
account returns are price returns. Declare the cash with `cash deposit` if you
want to see it. Set a per-asset withholding tax with
`asset edit aapl --withholding 15%` to net the amounts. Recording any *manual*
`dividend` transaction for an asset in an envelope disables the automatic ones
for that asset in that envelope (no double counting; the same fund held in
another envelope keeps its automatic coupons); manual dividends are assumed
already net.

**Comparing and isolating pockets.**

```sh
finador perf "PEA Zephyr"                  # one envelope
finador perf --account "PEA Zephyr"          # the same, said explicitly
finador perf --account pea equities/world    # that group, inside that envelope
finador perf equities/world                  # a group subtree
finador perf --label retraite                # all positions tagged with a label
finador perf --exclude CW8,AAPL             # whole portfolio minus two lines
finador value equities/world                 # group value
finador value --label retraite               # value of a label subset
finador value --exclude CW8                  # without one asset
finador value --by account --net             # net worth, one line per envelope
finador chart equities --from 2025-01-01     # one pocket, custom window
finador chart --account "CTO Meridia"        # one envelope's curve
```

Compute performance or value of a subset by **envelope** (`"PEA Zephyr"`, or
`--account "PEA Zephyr"` when the name could also read as a group or an asset), by
**group** (`equities/world`), or by **label** (`--label retraite` - all positions
tagged with that label, regardless of envelope). Combine with `--exclude` to drop
specific assets: `finador perf --label retraite --exclude CW8` works. Labels are
attached to (account, asset) pairs via `finador label add`. Exclusions accept any
asset reference (ticker, ISIN, name) and remove the assets *and their flows* from
the TWR, labelling the output `(excluding …)`.

**What-if analysis.**

```sh
finador value --what-if vizr=280 --net
finador value --what-if cw8=600 --what-if country=520000
```

**Unlisted holdings.** Declare a `security` with no usable ticker, record what
you bought (`asset buy`, its quantity and cost: until a valuation exists the
position is worth its cost), then maintain dated `asset set` valuations, each
read as the value of the quantity held that day (a later buy or sell rescales
it per share). A valuation of a security the account does not hold is refused.
The change between two valuations of a security is performance. A property
needs no buy: each `asset set` is the whole estimate, a re-declaration that
perf treats as an external flow (neutral), never as performance.

**Fixing history.** `tx list --asset cw8` → `tx edit <id-prefix> --qty 12 --total 6600` →
done; every figure recomputes. `asset edit` renames, regroups, retickers or
realiases without touching the ledger. Reference collisions (an alias equal to
another asset's ticker, …) are rejected to keep resolution unambiguous. The file
is an append-only journal, so a correction (`tx edit`, `tx rm`, even on an old
entry) appends a small record rather than rewriting the file - friendly to
git-synced storage. `finador compact` rewrites a minimal journal, dropping the
superseded records; rarely needed.

**Concurrent access.** The web server and the CLI can share the file: writes are
protected by optimistic locking. If another process wrote since you opened, the
save fails with *"file modified by another process since it was opened - retry
the command"* instead of silently overwriting. (A long-running `serve` whose file
was modified by the CLI will refuse further web writes until restarted.)

**Backup & recovery.** The previous version of the file is kept next to it as
`.bak` on every save. Both are fully self-contained - password parameters live in
the authenticated header. A wrong password and a corrupted file are
indistinguishable by design.

**Keychain behavior (macOS).** A typed password is cached *after* a successful
decrypt, per (file, terminal) pair, for `keychain-ttl` (12 h default). `finador
lock` forgets everything; `--no-keychain` never stores. On other platforms (or
with no terminal), use `FINADOR_PASSWORD`.

## Use a private GitHub repo (optional)

By default your data is a local file (`~/.local/share/finador/finador.fin`). Optionally, finador keeps it in a
**private GitHub repository** and syncs transparently, so you use the same portfolio from
several machines. The repo holds only the **encrypted** file, and the token is scoped to that
one repo. Local mode stays the default and the fallback.

**One-time setup**

1. Create a **private** repo on GitHub, e.g. `you/finador-data` (empty is fine).
2. Create a **fine-grained personal access token** at
   <https://github.com/settings/personal-access-tokens> (Settings → Developer settings →
   Fine-grained tokens → Generate new token). Set **Repository access → Only select
   repositories →** your repo, and the single permission **Contents: Read and write**
   (*Metadata: Read* is added automatically). A free account is enough. The token carries an
   expiry; renew it later by regenerating it on GitHub and re-running `finador remote login`.
3. Point finador at it and store the token (macOS Keychain):
   ```sh
   finador remote set you/finador-data --path finador.fin
   finador remote login          # paste the token  (or: export GITHUB_TOKEN=…)
   finador init                  # creates and pushes the encrypted file
   ```
   **If your repo's default branch isn't `master`** (e.g. `main`), add `--branch main` to
   `remote set` - finador defaults to `master` and does **not** auto-detect the repo's branch.

   **Already have a populated `~/.local/share/finador/finador.fin`?** Don't run `init` (it would start empty).
   After `remote set` + `remote login`, migrate it in one command:
   ```sh
   finador remote adopt          # uploads ~/.local/share/finador/finador.fin as-is (still encrypted), then reads it
   ```
   On another machine, repeat steps 1-3 with the same repo/token (and matching `--branch`),
   then run any command - it pulls the existing `finador.fin`.

**How sync works**

- **Reads** use a local working copy, refreshed from GitHub when it's older than an hour
  (configurable via `readPullAfter`). `finador sync` forces a refresh now.
- **Writes** pull the latest first, apply the change, then push immediately - **each save is a
  commit**, so GitHub shows your history with the small per-change append-log diffs.
- **Offline**, a write succeeds locally and is pushed on the next online command (or `sync`).
- If another machine pushed meanwhile, finador **reconciles automatically** - the same
  union / last-writer-wins / merge as [`finador merge`](#reconcile-two-machines); random ids +
  timestamps make it lossless for independent changes, and a true same-instant conflict asks
  you to choose.

**Good to know**

- The repo contains only the **AES-256-GCM-encrypted** ledger - a leaked repo reveals nothing.
  The token lives in the Keychain (never in the config or logs); `finador lock` forgets it.
- The **market cache stays local** (it's regenerable) - only the ledger travels, keeping the
  repo small and the diffs clean.
- `finador remote show` prints the mode and sync state; `finador remote off` returns to local;
  `finador --db <path> <cmd>` forces local for a single command.
- Config lives in `~/.config/finador/config.json` (plain JSON, editable by hand).

## Data model & security

- The transaction ledger is the single source of truth; positions, tax bases and
  series are replays. Transaction ids are stable and never reused.
- File layout: a clear JSON header line (format, Argon2id parameters, salt,
  file id) followed by one AES-256-GCM-encrypted record per line, hash-chained
  and closed by an authenticated trailer - the header is authenticated (AAD),
  so any tampered, reordered or truncated byte fails decryption. Atomic writes
  (tmp + fsync + rename). The full spec is [docs/FORMAT.md](docs/FORMAT.md).
- KDF: Argon2id, time=3, memory=64 MiB. Parameters are bounds-checked before
  derivation, so a forged file cannot OOM the process.
- No telemetry, no external resources. The only network calls are the quote
  sources (Yahoo, then FT and Morningstar as fallbacks; never with `--offline`)
  and, in GitHub mode, the GitHub Contents API that syncs the encrypted file.

Implementation notes and trade-offs are journaled in
`docs/DECISIONS.md`; the ledger design notes (accounts, assets, cash, storage)
live under `docs/design/`.

## Assumed limits

Yahoo quotes are unofficial. Automatic dividends are gross unless you set a
per-asset withholding. Per-line tax in breakdowns is a per-position approximation
(the total follows the exact per-envelope rule - a footnote says so when they
differ). No benchmark comparison yet. Last-writer wins across processes (with
conflict detection, see above). Exit code is always 1 on error.
