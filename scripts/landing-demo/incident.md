# Incident: checkout latency, 27 Nov

**Impact:** 18 minutes of slow checkouts (p95 4.2 s) for about 6% of users. No data loss.

## Timeline

| Time (UTC) | Event |
|---|---|
| 09:12 | Latency alert fires |
| 09:15 | On-call confirms a slow database query |
| 09:24 | Missing index added |
| 09:30 | Latency back to normal |

## Root cause

A new report query scanned the `orders` table without an index:

```sql
CREATE INDEX orders_created_at ON orders (created_at);
```

## Follow-ups

- [x] Add the index
- [x] Alert on query time above 1 s
- [ ] Review report queries before release
