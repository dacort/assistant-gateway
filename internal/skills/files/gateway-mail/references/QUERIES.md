# Gmail query patterns

`search_mail` passes `query` to Gmail search. The gateway may add a lookback
limit (`newer_than:`) from policy, so very old mail may not appear.

| Goal | Query |
|---|---|
| From a person | `from:alice@example.com` or `from:alice` |
| To the owner from a domain | `from:@stripe.com` |
| Exact subject words | `subject:"quarterly review"` |
| Recent unread | `is:unread newer_than:3d` |
| Receipts | `subject:(receipt OR invoice) newer_than:30d` |
| With attachments | `has:attachment filename:pdf` |
| A thread with someone about a topic | `from:bob (offsite OR venue)` |
| Exclude newsletters | `-category:promotions -category:social` |
| Starred / important | `is:starred` / `is:important` |
| Date range | use the `after` / `before` arguments (YYYY-MM-DD) |

Tips:

- Combine terms with spaces (AND), `OR`, and parentheses.
- `-term` excludes. `"exact phrase"` matches a phrase.
- Start with `limit: 5`; ask for the next page only if the answer isn't there.
