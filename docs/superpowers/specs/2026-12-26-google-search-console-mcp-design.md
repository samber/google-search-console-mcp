# Google Search Console MCP: design

Date: 2026-12-26. Status: implemented locally, not deployed, never run against a real Google account.

## 1. Goal

A remote, multi-tenant MCP server that lets Claude, ChatGPT and other MCP clients read and manage the user's own Google Search Console account. It answers "why did my traffic move?", "is this page indexed?" and "is my sitemap fine?".

Out of scope: rank tracking of other sites, crawling pages, Google Analytics, the "Request indexing" button (no API), and any storage of search data.

## 2. Decisions

- Architecture: copied from google-contacts-mcp. Same packages, flags, environment variables, metrics, `/health`, shutdown and plugin bundles, so the MCP repos stay in sync. `internal/mcpauth` differs by its import paths only.
- Changes allowed (owner, 2026-12-26): everything the API allows. Reads, sitemap submit and delete, property add and delete.
- Scopes: `openid`, `email`, `https://www.googleapis.com/auth/webmasters`. The read-only scope is not offered: it would need a second consent variant for little gain.
- MCP scope: `search_console`. Google callback: `/oauth/google/callback`.
- Nothing from Search Console touches disk or logs.

## 3. Tools

| Tool                       | Kind             | Bound               | Google requests                                                            |
| -------------------------- | ---------------- | ------------------- | -------------------------------------------------------------------------- |
| `list_properties`          | read             |                     | 1                                                                          |
| `query_search_analytics`   | read             | 1,000 rows per page | 1, or 2 on the first page of a grouping by query                           |
| `compare_search_analytics` | read             | 500 rows            | 2, or 4 with a dimension, plus 1 or 2 controls with a filter and no totals |
| `find_query_overlaps`      | read             | 100 queries         | 1                                                                          |
| `inspect_urls`             | read             | 20 URLs             | 1 per URL                                                                  |
| `list_sitemaps`            | read             | 500 sitemaps        | 1                                                                          |
| `submit_sitemaps`          | idempotent write | 10                  | 1 per sitemap                                                              |
| `delete_sitemaps`          | destructive      | 10                  | 1 per sitemap                                                              |
| `add_properties`           | idempotent write | 10                  | 1 per property                                                             |
| `delete_properties`        | destructive      | 5                   | 1 per property                                                             |

- `compare_search_analytics` exists because the comparison is the question users ask, and joining two large answers in the model's context is slow and wrong.
- Sorting and metric thresholds run on the server: Google sorts by clicks only.
- Default ranges cover final days only (28 days ending 3 days ago, Pacific time), so numbers do not change afterwards. `data_state` `all` opts into fresh data.
- When Google returns its maximum of 25,000 rows, the answer says that rows may be missing.
- An added property is unverified and has no data. The API used here cannot verify ownership, so the tool tells the assistant to send the user to Search Console.

## 4. Errors and quotas

- A failure of one item stays on that item. A failure of the account (revoked access, quota, rate limit) stops the batch: the call fails when nothing changed, and returns the results when an item did.
- Google's load quota (`ErrQuotaExceeded`) is never retried: the message asks to wait, or for a shorter range or fewer dimensions.
- Calls that fan out cost 1 more token per 10 Google requests in the per-user limits.

## 5. To check on a real account

- Error reasons of quota and permission failures.
- Answers for an unverified property.
- Hourly, branded and generative AI data: shapes come from Google's reference only.
- Class of the `webmasters` scope, and what verification asks for.
- Whether deleting and adding back a property needs a new ownership proof.
- Hostnames of the website and of the MCP server.
