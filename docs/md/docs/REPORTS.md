# Reports

Reports totals this wallet's history for the dates you pick. It reads transactions the wallet already has. It does not scan the chain again and it does not store a separate report.

Open it from the dashboard: **Wallet → Reports**. Show or hide that menu under **Settings → Display & menu**.

## Generate a report

1. Pick **From** and **To** dates.
2. Choose **Generate report**.

The page loads history from `GET /api/wallet/txs` (`type=all`, 100 rows per page, up to 40 pages) and keeps rows inside the date range.

You then see:

- A header with the date range, when the report was generated, and the timezone (for example `Europe/Lisbon`)
- **Received**, **Sent**, **Miner fees**, and **Net**
- A table with date and time (local offset included), type, amount, miner fee, address, and transaction id

**Received** is incoming transactions only. Change that comes back to this wallet when you send is not counted as received, and those change rows are omitted. A send row uses the recipient address (the output that is not yours), not the change address or the address you spent from.

**Sent** is the amount sent to the recipient (for example 1 DOGE). **Miner fees** are the network fee on those same sends (for example 0.01 DOGE paid to the miner). **Net** is received minus sent minus miner fees, so the fee is part of the cost of sending. CSV export also has `fee_doge` and `spent_doge` (amount + fee) on send rows.

## Export

- **Export CSV** downloads a summary line (range, generated time, timezone, totals) and then the rows. Each row has `datetime` with the local offset and a `timezone` name.
- **Export JSON** downloads the same summary and rows, including `generated_at` and `timezone`.
- **Printable view** opens a print page in the browser (or the print dialog if a new tab is blocked). The page shows the generated time, timezone, totals, and each transaction time. There is no PDF library in the node.

History search and type filters on the History page are separate. A report uses the date range on this page.

## What it does not do

- It does not invent transactions. If history is still catching up, the report only includes rows the wallet has indexed.
- It does not write a new chain index.

Related: [WALLET.md](WALLET.md), [WEB_UI.md](WEB_UI.md).
