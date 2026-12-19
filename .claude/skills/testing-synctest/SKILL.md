---
name: testing-synctest
description: Use when writing or fixing tests for time-bound, async, or concurrent Go code — flaky `time.Sleep`/`Eventually` loops, scheduler/ticker tests, goroutine synchronization tests, or any test that "waits for something to happen". Enforces `testing/synctest` (Go 1.25+) over real-time polling. Examples: "fix this flaky test", "test this scheduler", "wait for goroutine", "test with ticker", "deterministic timing"
---

# testing/synctest (Go 1.25+)

## The Core Rule

**Real-time tests are slow or flaky. Pick two.** If the test waits long enough to be reliable, it's slow. If it's fast, it's flaky. `testing/synctest` is the fix.

Use `synctest` whenever a test would otherwise need:
- `time.Sleep` to "wait for something to happen"
- `require.Eventually` with a timeout to poll for an async outcome
- `time.NewTicker` / `time.NewTimer` to drive background work
- Manual goroutine + channel synchronization to wait for completion

## The API (Two Functions)

```go
package synctest

// Test runs f in a new "bubble" with fake time.
func Test(t *testing.T, f func(*testing.T))

// Wait blocks until every goroutine in the bubble is durably blocked.
func Wait()
```

## The Pattern

Replace real-time polling with `synctest.Test` + `synctest.Wait`:

```go
// BEFORE — flaky polling
require.Eventually(t, func() bool {
    return db.GetStatus() == "done"
}, time.Second, 10*time.Millisecond)

// AFTER — deterministic
synctest.Test(t, func(t *testing.T) {
    doWork()
    synctest.Wait()
    assert.Equal(t, "done", db.GetStatus())
})
```

## Time Behavior in a Bubble

- Time starts at `2000-01-01 00:00:00 UTC`.
- **Time only advances when every goroutine is durably blocked.** Think of the bubble as an "infinitely fast computer" — computation is instantaneous, time passes only when nothing else can happen.
- `time.Sleep(10 * time.Second)` returns immediately, then reports 10s elapsed.
- `t.Context()` works inside bubbles.

## Durable Blocking — What Counts

A goroutine is *durably* blocked when only another goroutine in the same bubble can unblock it:

| Durable (counts toward quiescence) | Not durable (does NOT count) |
|---|---|
| `time.Sleep`, `time.Ticker`, `time.Timer`, `time.AfterFunc` | I/O (files, pipes, **network**) |
| Send/receive on channels created in the bubble | Syscalls, cgo, anything not pure Go |
| `sync.WaitGroup` (associated with the bubble) | `sync.Mutex` / `RWMutex` (explicit design choice) |
| `sync.Cond.Wait` | Channels created outside the bubble |
| `select{}` (empty select) | Globals / shared state across bubbles |

**Critical:** I/O — including loopback network — is NOT durably blocking. Tests of networked code need `net.Pipe()` or similar fakes.

## Bubble Exit Rules

- `synctest.Test` waits for all goroutines to exit before returning.
- **Time stops advancing once the root goroutine returns.** A still-running `time.Ticker` or `time.Sleep` will deadlock the bubble at that point.
- If a bubble deadlocks, the test panics with a stack trace showing which goroutines are durably blocked.

## Concurrent Package Gotchas

### Mutexes
`sync.Mutex` is NOT durably blocking. This is intentional — mutexes often guard globals, and bubbled goroutines frequently need to acquire locks held outside the bubble. Implication: don't write tests that block *only* on a mutex; ensure something else (time/channel/waitgroup) is also involved.

### Channels — bubble-scoped
A channel belongs to whichever bubble created it. Operating on a bubbled channel from outside is a panic. Global channels (created outside any bubble) work fine from inside.

### WaitGroup — bubble-scoped
Same rule: a `WaitGroup` is associated with the bubble on its first `Go` or `Add` call.

## Standard Patterns

### Scheduler with periodic ticker

```go
synctest.Test(t, func(t *testing.T) {
    scheduler := NewScheduler(svc)
    scheduler.interval = time.Millisecond  // fake time, fires instantly
    require.NoError(t, scheduler.Start())

    synctest.Wait()  // immediate settle done, ticker durably blocked on time

    // assert state
    scheduler.Stop()
})
```

### Goroutine + side effect

```go
synctest.Test(t, func(t *testing.T) {
    done := false
    go func() { done = true }()

    synctest.Wait()  // synchronizes: race detector stays quiet
    assert.True(t, done)
})
```

### io.Copy / async-write verification

```go
synctest.Test(t, func(t *testing.T) {
    r, w := io.Pipe()
    defer w.Close()
    var buf bytes.Buffer
    go io.Copy(&buf, r)

    w.Write([]byte("data"))
    synctest.Wait()  // wait for Copy to consume the write
    assert.Equal(t, "data", buf.String())
})
```

## Clock-Dependent Tests (the date, not the duration)

A test that reads the real clock for *today's date* is time-bound too, even with no sleeping in it: whether the weekday is a working day, which quota period a date falls in, whether tomorrow is a business day. Those move under the test when the calendar does, and the test goes red with no code change.

Pin the clock in a bubble and write the dates out.

```go
synctest.Test(t, func(t *testing.T) {
    db, cleanup := setupWFHTestDB(t)
    t.Cleanup(cleanup)
    svc := NewService(db, testConfig())

    // Monday, and the first day of a quota period (anchor 2026-01-05,
    // 14-day periods, so this one runs to 2026-03-15). Every date below
    // counts in the same period, whichever day the suite runs on.
    testutil.PinClock(t, time.Date(2026, 3, 2, 9, 0, 0, 0, time.Local))

    const today = "2026-03-02"
    const tomorrow = "2026-03-03"
    ...
})
```

- `testutil.PinClock(t, at)` sleeps to an instant and checks the date landed where the test asked. The bubble clock starts at 2000-01-01 and only advances when every goroutine is durably blocked, so sleeping 26 years costs nothing.
- **Build the instant in `time.Local`.** A UTC instant is a different date in some timezones, which just moves the flake.
- **Pin before anything starts background work**: the clock cannot advance while another goroutine is blocked on I/O.
- Everything the test asserts on should then be an absolute date or derived from the pinned `time.Now()`, never `time.Now().UTC()` mixed with local.

### Do not work around the real calendar

These all look harmless and all broke here:

| Workaround | Why it fails |
|---|---|
| `t.Skip` on a weekend | A coverage hole: the test simply does not run two days a week |
| `NextBusinessDay(time.Now())` | Still drifts when the period boundary or the weekday moves |
| "the next two days in the current period" | The period boundary moves; one day ends up in the next period |
| Pinning today's date in UTC while the code reads the local one | They differ in the hour after local midnight |

If a test needs a specific instant, give it one.

## Migration Checklist

When converting a flaky real-time test to `synctest`:

1. Wrap test body in `synctest.Test(t, func(t *testing.T) { ... })`.
2. Remove `time.Sleep` and `require.Eventually` — replace with `synctest.Wait()` after the operation that triggers the async work.
3. Move `t.Cleanup` calls inside the bubble closure (they must be registered in the same bubble as the resources they clean up).
4. Verify no real I/O is needed inside the bubble (use fakes like `net.Pipe` if network is involved).
5. If the test is purely synchronous, it doesn't need `synctest` — leave it alone.
6. Run with `-race` to confirm `synctest.Wait()` is providing the synchronization you expect.

## Verification

```bash
# Run repeatedly — should be 100% deterministic
go test ./pkg/ -count=200 -run TestX -race
```

If the test still flakes with `synctest`, suspect: (a) real I/O leaking in, (b) the operation you're waiting for isn't actually triggering, (c) a goroutine outside the bubble is involved.

## When NOT to Use

- Pure synchronous functions — no benefit.
- Code that fundamentally requires real wall-clock time (e.g., testing actual `time.After` rate-limiting in production). For these, accept the flake and use generous timeouts.
- Tests of pre-Go-1.25 codebases — `testing/synctest` is Go 1.25+. Fall back to generous `Eventually` with `time.Second+` timeouts.

## Reference

- Blog post: https://go.dev/blog/testing-time
- Package docs: https://pkg.go.dev/testing/synctest
