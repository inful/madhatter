# Rotation fairness over time

How the HAT-day delegation works, what it guarantees, and where the guarantees stop. Written for
operators (who live with the rota) and developers (who change the engine). Every claim below cites
the code it comes from; every number is either derived from that code or measured by running the
engine (the recipe is at the end).

---

## How the delegation works

### The roster is a slot list, not a list of names

The engine never stores "Alice has the HAT on Tuesday". It stores a **slot number** into the list of
active team members, and that list is ordered by name:

```sql
-- internal/database/sqlc/queries/team_members.sql:5-11
SELECT id, name, ... FROM team_members WHERE is_active = 1 ORDER BY name;
```

`ORDER BY name` is SQLite's binary collation, so capitalised names sort before lower-case ones
(`"Bob"` before `"alice"`). The slot is `members[index]` (`internal/rota/engine.go:143`), and the
index is the only thing that is persisted.

### R1 — the original (rostered) HAT

The state is one row in `r1_rotation_state`: `(last_date, last_index, last_member_id)`, the date of
the last original assignment written, the slot of the member on it, and the member themselves
(`migrations/000018_add_r1_rotation_state.up.sql:9-12`,
`migrations/000034_add_r1_rotation_member.up.sql:1-22`,
`internal/database/sqlc/queries/r1_rotation_state.sql:13-30`). The table is constrained to one row
(`id = 1`), which is what migration `000030` fixed — before that, every write appended a row and the
keyless read always returned the *oldest* one, freezing the anchor at the first day ever written
(`migrations/000030_fix_r1_rotation_state.up.sql:1-27`).

The rotation follows the **member**, not the slot: the slot of the anchor member in the *current*
member list, plus the number of working days in between. The stored slot is the fallback for an
anchor member who has left the team.

```go
// internal/rota/engine.go:735-741
case currentDate.After(lastDate):
	delta := e.workingDaysBetween(lastDate, currentDate)
	return anchorIndex(anchor, lastIndex, delta, teamSize), nil
```

and a working day is a weekday that is not a holiday:

```go
// internal/rota/engine.go:684-693
for d := from; d.Before(to); d = d.AddDate(0, 0, 1) {
	if e.shouldSkipDate(d) { continue }
	count++
}
```

So **R1 advances by exactly one person per working day**. The state is written only after a
successful assignment write, so a failed write leaves the anchor untouched and a retry picks up at
the same slot:

```go
// internal/rota/engine.go:250-253
if _, err := e.db.CreateRotaAssignment(ctx, dateStr, coveringMember.ID, false, nil); err != nil {
	return err
}
return e.advanceR1RotationState(ctx, currentDate, r1Index)
```

### R2 — the cover rotation

R2 is independent of R1 and lives in `cover_rotation_state`
(`migrations/000017_cover_rotation_state.up.sql:9-13`). `last_index` is the slot of the person who
**actually covered** `last_date`, not the slot the algorithm started looking at:

```go
// internal/rota/engine.go:321-325
func (e *Engine) recordActualCoverSlot(ctx context.Context, d time.Time, members []database.TeamMember, coverID string) {
	if actualIndex := e.findMemberIndex(members, coverID); actualIndex >= 0 {
		_ = e.commitCoverRotationState(ctx, d, actualIndex)
	}
}
```

The candidate for a later date is that slot plus the working days in between, modulo the team size:

```go
// internal/rota/engine.go:518-525
case currentDate.After(lastDate):
	delta := e.workingDaysBetween(lastDate, currentDate)
	return modNonNegative(lastIndex+delta, teamSize), nil
```

`findCover` then walks forward from the candidate to the first member who is not on leave
(`internal/rota/engine.go:275-295`). If nobody can cover, no cover row is written and the person who
is on leave stays the only assignment for that day (`internal/rota/engine.go:181-190`,
`internal/rota/engine.go:759-762`).

### The rolling window and "static as possible"

`EnsureSchedule` keeps the next 14 days filled and only writes to dates that have no assignment
yet (`internal/rota/maintenance.go:37-52`, `internal/rota/maintenance.go:185-198`). Days that
already exist are never rewritten. `RegenerateSchedule` is the only path that deletes and rebuilds
(`internal/rota/maintenance.go:244-279`).

### A third anchor, used only for bookkeeping

`ReassignCovers` runs on every server start (`cmd/root.go:228-230`). It uses its own anchor
(`last_reassign_date`, `last_reassign_index`, `migrations/000020_reassign_anchor.up.sql:25-26`) so it
cannot disturb the ad-hoc anchor, and the algorithm reads the run's in-memory state rather than the
persisted anchor (`internal/rota/engine.go:573-600`). The anchor is a "last completed reassign"
checkpoint and nothing else (`internal/rota/reassign.go:51-57`).

---

## Fairness properties at a glance

| Property | Holds? | Evidence | Under what conditions it breaks |
| --- | --- | --- | --- |
| With a fixed roster of N members, every member gets exactly one HAT day per N working days | **Yes** | `internal/rota/engine.go:667-673` + `internal/rota/engine.go:684-693`; measured: 53/53/52/52/52 over 262 business days | Never, for the rostered (R1) assignment |
| Weekends and public holidays do not consume a rotation slot | **Yes** | `internal/rota/engine.go:129-131` (holidays skipped), `internal/rota/engine.go:684-693` (holidays not counted) | A holiday added *after* the anchor shifts the not-yet-generated days by one slot — a one-off phase shift, not a fairness loss |
| With a fixed roster, nobody does two HAT days in a row | **Yes** | measured: longest run of 1 over 262 business days; `internal/rota/consecutive_hat_test.go:22-60` allows at most two in a row when two of four members are on leave | The first working day after a member joins |
| A joining member gets a full share straight away (no ramp-up) | **Yes** | `internal/rota/engine.go:90` (roster read per call), `internal/rota/engine.go:139-143` | — |
| A joining member does **not** make anybody do two days in a row | **Yes, since v0.46.3** | the anchor is the member, not the slot (`migrations/000034_add_r1_rotation_member.up.sql`); measured: the longest run is 1 at every team size | — |
| A departing member does not make anybody do two days in a row | **Yes** | measured: longest run of 1 across a removal | — |
| A departing member does not leave anybody waiting longer than their share | **Yes, since v0.46.3** | the anchor is the member, not the slot; measured: every member waits exactly their fair spacing | — |
| Regenerating the schedule reproduces the same rota | **Yes** | `internal/rota/regenerate_test.go:13-73`; measured: identical rota, whole range and sub-range | The roster or the holiday calendar changed since the original generation |
| A re-deploy (the startup `ReassignCovers`) does not move the HAT | **Yes** | `internal/rota/engine.go:944-951`, `internal/rota/reassign_keeps_cover_test.go:59-98`; measured over three consecutive runs | The cover's member can no longer serve (left the team, or is on leave that day) |
| Covers are shared fairly over a long run | **Yes, since v0.46.5** | the rotation advances one slot per cover (`internal/rota/engine.go:610-621`); measured: the covers of a month-long leave spread across the team | — |
| The R1 anchor always points at the last day written | **Yes, since v0.46.6** | `internal/rota/engine.go` no longer writes an anchor older than the stored one; `internal/rota/r1_anchor_test.go` | — |
| Refilling a hole after a member is deleted leaves the rota fair | **Yes, since v0.46.6** | measured by the harness's `hole` scenario at every team size: the rostered days stay within a spread of two | A refilled day can land next to a day the same member already had: the days around the hole were written before the team changed |
| The split of the cover work does not depend on the order the leave requests arrived in | **Yes, since v0.46.6** | `internal/rota/cover_order_test.go`: the same two leaves, processed in either order, produce the same covers | — |
| A day with no possible cover says so | **Yes, since v0.46.6** | the dashboard and the calendar say "nobody is covering" instead of naming the absent member | — |

---

## The strategy (as of v0.46.6)

Five rules remove the consecutive HAT days, and none of them costs fairness.

**The rotation follows the person, not the slot.** The anchor used to be a slot number in the
alphabetical member list, so a roster change shifted what every slot meant: the person on duty the
day before a colleague joined was the person on duty the day after, and the member whose slot the
change passed over waited twice their fair spacing. The anchor is now the member, and the slot is
derived from the current list at read time, so a roster change is a no-op for the rotation.

**A cover skips the people who are on duty next door.** A cover lands next to somebody's own rota
day often enough to matter: the cover day is one working day before or after the cover's own day,
so they are on duty two days running. The picker now skips the members who are on duty the day
before or the day after, and falls back to the first one who is free when the team is too small to
have an alternative.

**The cover rotation advances one slot per cover.** It used to advance by the number of working
days between two covers, which froze it: with a team of N and covers N working days apart — which
is what a long leave produces — the advance was N, which is N mod N, and the same colleague covered
every day of the absence. The rotation now moves one slot per cover, so the next candidate is the
member after the one who covered last.

**The covers are assigned by walking the whole active leave set.** The cover rotation is a sequence,
so with a single shared counter the split of the cover work depended on the order the leave
requests happened to be processed in: two colleagues could end up with very different shares of the
same absence. The leave-change path now walks every active leave, in start-date order and then by
member, from a clean cursor (`internal/rota/engine.go`, `AssignCoversForActiveLeaves`), so the
result is a function of the rota.

**The anchor does not move backwards.** A gap in the middle of the schedule — left by a member who
was deleted — is an older day than the anchor. Writing it used to move the anchor back to it, and
every day written after that derived from the gap instead of from the day that was really last.
The anchor now only ever moves forward.

Measured by the fairness harness, over nine team sizes (2, 3, 4, 5, 6, 8, 10, 12, 13):

| Scenario | Before | After |
| --- | --- | --- |
| A member joins | longest run 2, wait up to 2× the fair spacing | longest run **1**, wait the fair spacing |
| A member leaves | one member waited twice their new spacing | every member waits the fair spacing |
| Churn (one in, one out every two months) | wait up to 2× the fair spacing | wait the fair spacing |
| Leave week by week | longest run 2 | longest run **1** (2 in a team of three, where there is no alternative) |
| A month-long leave | longest run 2 | longest run **1** (2 in a team of three) |
| A month-long leave — the *duty* spread (the covers) | 8 at five members, 4 at twelve | 6 at five members, 3 at twelve |

The rota's own distribution is unchanged: the spread inside every stretch with a constant roster is
1 at every size, before and after. The duty spread is the same or smaller.

---

## 1. Steady state

**Finding: with a fixed roster of N active members the distribution is exactly equal. The cycle is N
working days. Holidays and weekends do not consume a slot.**

The slot advances by one per working day and only working days count
(`internal/rota/engine.go:671-673`, `internal/rota/engine.go:684-693`), so over any N consecutive
working days every member holds the rota exactly once.

Measured (five members, the whole of 2024, no leave):

```
262 business days
Alice 53   Bob 53   Carol 52   Dave 52   Erin 52      spread = 1
longest run of consecutive HAT days, per member: 1
business days between a member's own two HAT days: 4 (= N - 1)
```

The spread of 1 is only the ragged edge of the year: 262 days is 52 full cycles plus two days, and
the first two members of the cycle take the remainder.

**Holidays.** A holiday is skipped twice over: `processDate` returns without writing
(`internal/rota/engine.go:129-131`) and `workingDaysBetween` does not count it
(`internal/rota/engine.go:687-689`). A holiday week therefore removes days from the rota without
moving anybody's turn.

Measured (five members, 2024, ten public holidays including a whole Monday-to-Friday week):

```
252 business days          (262 - 10)
Alice 51   Bob 51   Carol 50   Dave 50   Erin 50      spread = 1
longest run of consecutive HAT days, per member: 1
```

A holiday week is not a wasted rotation slot. It is a week with fewer HAT days for everyone.

**One member.** `modNonNegative(x, 1)` is always 0 (`internal/rota/engine.go:698-704`), so a
one-person team means that person is on duty every working day. Measured: Alice alone, every
business day.

**Empty team.** `GenerateSchedule`, `GenerateMissingDays` and `RegenerateSchedule` all refuse with
`no active team members` (`internal/rota/engine.go:95-97`, `internal/rota/maintenance.go:138-140`,
`internal/rota/maintenance.go:251-253`). The existing rota is left untouched.

---

## 2. Roster changes

The rotation is a slot into an **alphabetical** list, so a join or a departure changes what each
slot number means, and the stored index keeps its value while its meaning moves.

### The algebra

Say the roster is `[A₀ A₁ … A₍N-1₎]` (slot numbers) and the anchor is `(D₀, i₀)`: on `D₀` the
member in slot `i₀` was on duty. The next working day `D₁` gets

```
index(D₁) = (i₀ + workingDays(D₀, D₁)) mod N_new
```

`workingDays(D₀, D₁)` is 1 (the next working day), so `index(D₁) = (i₀ + 1) mod N_new`.

* **A join at position p ≤ i₀** (the newcomer sorts at or before the last person on duty) shifts
  every slot from `p` upwards by one. The member who was on duty on `D₀` moves from slot `i₀` to
  slot `i₀ + 1`. Since `i₀ + 1 ≤ N_old < N_new`, `index(D₁) = i₀ + 1` — **the same person is on duty
  again on `D₁`**.
* **A join at position p > i₀ + 1** leaves the next day alone; the shift shows up as the slot
  counter climbs past `p`.
* **A departure at position p ≤ i₀** shifts slots from `p` downwards by one, so the member who was
  on duty moves from slot `i₀` to slot `i₀ - 1`. `index(D₁) = (i₀ + 1) mod (N_old - 1)`. For the
  same person to be on duty twice we would need `i₀ - 1 ≡ i₀ + 1 (mod N_new)`, i.e. `N_new` divides
  2 — possible only when the team shrinks to two members. **A departure does not produce two days
  in a row for a team of three or more.**
* The modulus change itself is what does the damage: the stored index was computed under `N_old`
  and is now interpreted under `N_new`.

### Worked example: a member joins

Five members — Alice, Bob, Carol, Dave, Erin — from 2024-01-01. Monday 2024-01-01 is Alice's day,
so the cycle is Monday→Alice, Tuesday→Bob, Wednesday→Carol, Thursday→Dave, Friday→Erin, and the
anchor after 2024-06-30 is `(2024-06-28, 4)` (Erin, a Friday).

On 2024-07-01 **Aaron** joins. Aaron sorts first, so the list becomes
`[Aaron, Alice, Bob, Carol, Dave, Erin]` and every old slot from 0 upwards shifts by one. Erin moves
from slot 4 to slot 5, and `index(2024-07-01) = (4 + 1) mod 6 = 5` — which is Erin again.

Measured:

```
2024-06-24  Alice
2024-06-25  Bob
2024-06-26  Carol
2024-06-27  Dave
2024-06-28  Erin      <- last day before the join
2024-07-01  Erin      <- the next working day: Erin again
2024-07-02  Aaron     <- the newcomer starts on his second day
2024-07-03  Alice
2024-07-04  Bob
2024-07-05  Carol
2024-07-08  Dave
2024-07-09  Erin
2024-07-10  Aaron
```

Per-person effect over the following cycle (261 business days, six members, fair share 43.5):

```
Aaron   44      (newcomer: a full share immediately, no ramp-up)
Alice   44
Bob     43
Carol   43
Dave    43
Erin    44      (the double booking)
```

So the change costs **one business day of extra waiting** to Alice, Bob, Carol and Dave: the
longest gap between their own HAT days went from 4 business days (fair in a five-person team) to 6,
one more than the fair 5 in a six-person team. It gives the newcomer a complete share on his first
day, and hands the extra half-day to the person who happened to be on duty that Friday.

### Does it re-converge?

Yes, immediately. From the first newly generated working day the rota is a clean `N_new`-slot cycle
in the new alphabetical order: every member gets exactly one day per `N_new` working days. What
takes a cycle is the *cumulative* count catching up, because the days before the change were
allocated under the old list. The residual imbalance is at most one day per member and it washes
out within `N_new` working days.

Note that the shift only reaches days that are generated *after* the change. Days that already have
an assignment are never rewritten (`internal/rota/maintenance.go:185-198`), so a join in the middle
of the visible fortnight leaves the published fortnight alone and moves the rota from the next
unwritten day onwards.

### Worked example: a member leaves

Bob (slot 1) is deactivated on 2024-07-01. The list becomes `[Alice, Carol, Dave, Erin]`, so Carol,
Dave and Erin each move down one slot, and the modulus changes from 5 to 4. The anchor is still
`(2024-06-28, 4)`, so `index(2024-07-01) = (4 + 1) mod 4 = 1` — slot 1 in the new list, which is
Carol.

Measured:

```
2024-06-24  Alice
2024-06-25  Bob
2024-06-26  Carol
2024-06-27  Dave
2024-06-28  Erin
2024-07-01  Carol      <- the new cycle starts here
2024-07-02  Dave
2024-07-03  Erin
2024-07-04  Alice
2024-07-05  Carol
```

Per-person effect over the following 261 business days, four members, fair share 65.25:

```
Alice 65    Carol 66    Dave 65    Erin 65
```

Nobody works two days in a row (longest run 1), and the totals are equal to within one day. But
**Alice waited 8 business days for her next day** (2024-06-24 → 2024-07-04) when her fair spacing
in a four-person team is 4 business days: the slot she occupied was passed over by the change.

A side effect worth knowing: with four members the cycle is four business days long, which does not
divide the five-day week, so the *weekday* a member is on duty drifts by one each week. Carol's
days run Monday, Friday, Thursday, Wednesday, Tuesday, Monday… In a five-person team the weekday
pattern is stable (Monday is always the same person) because five divides the week.

### The other production path: deleting a member

Deleting a member cascades to their assignments
(`internal/database/sqlc/schema.sql:67`, `migrations/000003_add_cascade_delete.up.sql:32-42`) and the web
handler then calls `HandleTeamChange` (`internal/web/team_handlers.go:548-557`), which calls
`EnsureSchedule` (`internal/rota/maintenance.go:228-233`). `EnsureSchedule` only fills the window
from **today** onwards (`internal/rota/maintenance.go:38-52`), so:

* the departed member's days in the past stay empty (a hole in the historical rota);
* the days inside the rolling window are refilled.

Refilling a hole is where the arithmetic bites hardest, because the deleted day is re-derived from
an anchor that still refers to the *old* team size. Measured — five members (Alice, Bob, Carol,
Dave, Erin) from 2024-01-15 to 2025-02-09, Bob deleted, the gaps refilled:

```
before        Jan 15 Alice, Jan 16 Bob,   Jan 17 Carol, Jan 18 Dave,  Jan 19 Erin, ...
after refill  Jan 15 Alice, Jan 16 Dave,  Jan 17 Carol, Jan 18 Dave,  Jan 19 Erin, ...
              Jan 22 Alice, Jan 23 Erin,  Jan 24 Carol, Jan 25 Dave,  Jan 26 Erin, ...
              Jan 29 Alice, Jan 30 Alice, Jan 31 Carol, Feb  1 Dave,  Feb  2 Erin, ...
              Feb  5 Alice, Feb  6 Carol, Feb  7 Carol, Feb  8 Dave,  Feb  9 Erin, ...
```

The four refilled days took slots 2, 3, 0, 1 in that order — a clean forward walk, but with a phase
that has nothing to do with the surviving assignments around it. The totals stay exactly fair (five
days each over twenty business days), but two pairs of consecutive HAT days appear (2024-01-29/30
for Alice and 2024-02-06/07 for Carol), and the R1 anchor moved **backwards** from `(2024-02-09, 4)`
to `(2024-02-06, 1)`.

The backwards move is legal in the code: `advanceR1RotationState` writes `currentDate` with no
check that it is later than the stored date (`internal/rota/engine.go:240`, `internal/rota/engine.go:253`).
It only bites when the hole is filled with a different team size; filling a hole with the *same*
team size reproduces the original assignment exactly (measured: deleting 2024-01-18 and refilling it
put Dave back on 2024-01-18).

---

## 3. Re-generation and re-deployment

### Regeneration

`RegenerateSchedule` deletes every assignment in the range and rebuilds it
(`internal/rota/maintenance.go:255-266`). The rebuild walks *backwards* from the current anchor to
the start of the range and then forwards, because the anchor normally sits at the end of the
generated window:

```go
// internal/rota/engine.go:675-678
default:
	delta := e.workingDaysBetween(currentDate, lastDate)
	return modNonNegative(lastIndex-delta, teamSize), nil
```

The backward walk is the exact inverse of the forward walk (working-day counts are additive over
contiguous intervals), so **regeneration reproduces the same rota** as long as the team size and the
holiday calendar are unchanged. This is pinned by
`internal/rota/regenerate_test.go:13-73` ("regeneration should preserve the original rotation
anchor"), and measured identical for both the whole range and a sub-range.

It stops being identical when:

* **the roster changed** — the backward walk uses the current team size, so the deleted days are
  re-derived under the new, differently sized ring (see the worked example above);
* **the holiday calendar changed** — `workingDaysBetween` counts holidays as they are at the moment
  of the call (`internal/rota/engine.go:687-689`), so a holiday added or removed inside the
  regenerated range changes the slot for every day after it.

### A re-deploy

`ReassignCovers` runs at every server start (`cmd/root.go:228-230`,
`internal/rota/reassign.go:82-136`). It:

1. reconciles — deleting covers whose original is no longer on leave
   (`internal/rota/maintenance.go:331-373`);
2. re-assigns covers for every active leave, using the reassign anchor
   (`internal/rota/reassign.go:153-158`);
3. **keeps an existing cover whenever the person covering can still serve**:

```go
// internal/rota/engine.go:944-951
if src == sourceReassign && canServe(a.MemberID) {
	// The person already covering can still serve: keep their cover.
	return a.MemberID, nil
}
```

`canServe` means "still an active team member and not on leave that day"
(`internal/rota/engine.go:790-805`). The reassign path never touches the original (R1) assignment
at all — it only ever reads and writes cover rows.

**So a re-deploy cannot move the HAT**, with one exception: if the person named on a cover can no
longer serve, the cover *is* re-pointed, and that day changes who is on duty. That is the correct
behaviour — the old cover was wrong — but it is the one path by which a deploy changes a day's HAT.
It is pinned by `internal/rota/reassign_keeps_cover_test.go:103-146`.

Measured: three consecutive `ReassignCovers` runs over a rota with a live leave — 0 covers changed
each time, and the HAT map before and after was identical.

Two more reasons a deploy can change a cover, both outside the cover algorithm:

* the startup hook resolves holidays from the live holiday service
  (`cmd/root.go:215-230`, `cmd/root.go:437-455`); an empty holiday set at that moment changes the
  working-day counts and therefore the candidates;
* a cover row marked `is_swapped = 1` is owned by the swap feature and is never re-pointed
  (`internal/rota/engine.go:934-939`).

---

## 4. Leave and covers

### Who is on duty when the rostered member is on leave

The slot is consumed by the **rostered** member, not by whoever happens to be absent. A member's
leave only matters on the days they were rostered; on the days somebody else was rostered, their
leave changes nothing (measured and pinned:
`internal/rota/cover_fair_test.go:199-213` — "No cover should be created when leave member was not
scheduled").

When the rostered member *is* on leave, the day gets two rows: the original (the absent member) and
a cover naming whoever is actually on duty (`internal/rota/engine.go:231-246`). The dashboard
prioritises the cover — "they're the one actually doing support"
(`internal/web/dashboard_matrix.go:208-228`).

### How the cover load is actually distributed

The R2 candidate advances by **the number of working days between two covers**, not by one per
cover:

```go
// internal/rota/engine.go:518-525
case currentDate.After(lastDate):
	delta := e.workingDaysBetween(lastDate, currentDate)
	return modNonNegative(lastIndex+delta, teamSize), nil
```

where `lastDate` is the date of the previous cover and `lastIndex` the slot of the person who
actually covered it. `findCover` then walks forward from the candidate to the first member who is
not on leave, and the anchor is updated to the **actual** cover's slot
(`internal/rota/engine.go:312-325`) — so the slots that were skipped over are consumed, and two
consecutive covers are always at least one slot apart when more than one person can serve
(`internal/rota/r2_actual_cover_test.go:42-123`).

This gives the rule that governs cover fairness:

> The cover rotation moves by `s` slots per cover, where `s` is the number of working days between
> two covers, reduced modulo the team size `N`. Only `N / gcd(s, N)` distinct members ever cover.
> If `s` is a multiple of `N`, **the rotation freezes and the same person covers every time**.

### The frozen rotation, measured

The worst case is the ordinary one: **one member on a long leave.** The absent member is rostered
every `N` working days, so the covers fall exactly `N` working days apart, and `N mod N = 0` — the
candidate never moves.

```
Five members (Alice, Bob, Carol, Dave, Erin), Alice on leave for March 2024:
  2024-03-04  cover = Bob
  2024-03-11  cover = Bob
  2024-03-18  cover = Bob
  2024-03-25  cover = Bob
  covers in March: Alice 0, Bob 4, Carol 0, Dave 0, Erin 0
```

```
Four members (Alice, Bob, Carol, Dave), Alice on leave for March 2024:
  covers in March: Alice 0, Bob 6, Carol 0, Dave 0
```

Other spacings measured, for contrast:

```
Six members, Alice and Dave on leave:   covers = Bob 3, Erin 4
                                         (the two leave members are 3 slots apart, so the step is 3;
                                          gcd(3,6) = 3 -> only 6/3 = 2 members ever cover)

Five members, Alice and Carol on leave:  covers = Bob 4, Erin 5
                                         (within each leave the step is 5 -> gcd(5,5) = 5, so each
                                          leave freezes on a single person; the two leaves froze
                                          on different people, because the second leave read the
                                          anchor the first one left behind)

Seven members, one leave a month:       covers rotate E,F,G,A,B,C,D,E,F,G,A,B
                                         (step 15, gcd(15,7) = 1 -> all seven share)
```

The last row is the good case: when the gap between covers is coprime with the team size, the
rotation visits everyone. The bad case is the *simplest* one.

### When the candidate for a cover is themselves on leave

`findCover` walks forward from the candidate, skipping anyone on leave
(`internal/rota/engine.go:275-295`). Two consequences:

* The skipped slots are consumed: the anchor records the **actual** cover's slot, so the next
  candidate starts from there (`internal/rota/engine.go:312-325`,
  `internal/rota/r2_actual_cover_test.go:42-123`). This is the fix for the old "the same person
  covers twice in a row" bug.
* If **everybody** is on leave, `findCover` returns an error, no cover row is written, and the day
  keeps only its original row — the person who is on leave is still the only assignment for that day
  (`internal/rota/engine.go:181-190`, `internal/rota/engine.go:759-762`). Measured with three
  members all on leave: the rota shows the absent member as the sole assignment for every day of
  the window, with no cover.

### Leave spanning many days

Each rostered day of the leave gets its own cover, and the covers of one leave are `N` working days
apart (the leave member's own rostered days). Under the frozen-rotation rule, **one colleague
covers the whole leave**. The leave member's own HAT count drops by the number of days they were
rostered during the leave, and the cover's rises by exactly the same amount.

---

## 5. Other things that bear on fairness over time

* **The R1 anchor can move backwards.** A hole in the middle of the schedule is refilled by writing
  an earlier date, and the anchor is written with whatever date was processed
  (`internal/rota/engine.go:240`, `internal/rota/engine.go:253`). `internal/rota/r1_anchor_test.go:23-51`
  pins "the anchor is the last date written", which holds for a forward generation but not after a
  hole refill. Measured: the anchor went from `(2024-02-09, 4)` back to `(2024-02-06, 1)`.

* **The order in which leaves are processed changes who covers.** The R2 anchor is a single shared
  row, so the second leave processed reads the anchor the first one left behind. Measured with five
  members and two long leaves, the covers were Bob ×4 and Erin ×5 — the split depends on which
  leave was processed first (`internal/rota/reassign.go:96-101` sorts leaves chronologically for the
  reassign path; the ad-hoc path processes one leave at a time, in whatever order the requests
  arrive).

* **A holiday added after the anchor shifts the not-yet-generated days.** `workingDaysBetween`
  counts holidays as they are at call time (`internal/rota/engine.go:687-689`), so declaring a
  public holiday between the anchor and a future date decreases the working-day count by one and
  moves that day's slot back by one — and every day after it, until the anchor passes the holiday.
  It is a constant phase shift, so the distribution stays exactly fair; it is the *dates* that move,
  not the shares.

* **Deactivating a member leaves their rota rows behind.** `DeactivateTeamMember` only sets
  `is_active = 0` (`internal/database/sqlc/queries/team_members.sql:42-49`); the cascade only fires
  on a real delete (`internal/database/sqlc/schema.sql:67`). Deactivating a user also deactivates
  the linked team member (`internal/web/user_admin_handlers.go:98-103`). The departed member's
  assignment rows survive, but the dashboard resolves names against the **active** member list only
  (`internal/web/dashboard_matrix.go:339-347`, `internal/web/dashboard_matrix.go:208-228`), so a day
  whose only assignment names a deactivated member shows nobody on duty. Delete the member (not
  deactivate) if the old rows should go with them.

* **`is_exempt_from_assignment` does not exempt anybody from the rota.** The flag excludes a
  member from the Assigned-WFH picker (`internal/database/models.go:34-42`), not from the HAT
  rotation: `GetActiveTeamMembers` filters on `is_active` only
  (`internal/database/sqlc/queries/team_members.sql:5-11`), so an exempt member still occupies a
  slot and still gets HAT days.

* **One original and one cover per date, and no more.** `UNIQUE(date, is_cover)`
  (`internal/database/sqlc/schema.sql:68`, `migrations/000001_initial_schema.up.sql:39`) means a
  date can hold a single rostered assignment and a single cover. A second original for the same
  date fails, and because the R1 anchor only advances on a successful write, the failed day leaves
  the rotation where it was (`internal/rota/engine.go:250-253`).

* **The old "stuck" bug is gone, but a new one replaced it.**
  `internal/rota/cover_rotation_stuck_test.go:26-111` guards the historical failure mode — a
  DB-anchored rotation that latched onto a future-dated cover and made one person cover every new
  leave. The date-derived rotation cannot recur (`internal/rota/engine.go:414-420`,
  `internal/rota/engine.go:490-536`). The frozen rotation described above is a different failure
  with the same symptom, and no test pins it.

---

## Where fairness breaks

Ordered by how much damage they do.

### 1. One person covers every day of a colleague's long leave — **fixed in v0.46.5**

**Mechanism (before).** The R2 candidate advanced by the number of working days between two covers,
modulo the team size. A long leave produces covers exactly `N` working days apart, and `N mod N =
0`, so the candidate never moved and `findCover` returned the same person every time.

**Cost (before).** One colleague did all the cover work for the whole leave, and nobody else got a
single extra day. Measured: Bob covered all 4 of Alice's March days in a five-person team, and all
6 in a four-person team.

**Fix.** The rotation advances one slot per cover (`internal/rota/engine.go:610-621`), so the next
candidate is the member after the one who covered last. Measured: the duty spread of a month-long
leave drops from 8 to 6 at five members and from 4 to 3 at twelve; the covers go to different
people. In a team of three or four there is nobody else to give the days to, and the spread stays
where it was.

### 2. A joining member makes the last person on duty work two days in a row — **fixed in v0.46.3**

**Mechanism (before).** The slot list shifts when the roster changes, and the modulus changes with
it (`internal/rota/engine.go:671-673`). For a join at or before the last person's slot, the next
working day's slot resolved to the same person again.

**Cost (before).** One person did two consecutive HAT days (measured: Erin on Friday 2024-06-28 and
Monday 2024-07-01), and every other member waited one business day longer than before.

**Fix.** The anchor is the member, not the slot: `r1_rotation_state.last_member_id` holds who was on
duty, and the slot is derived from the current roster at read time
(`migrations/000034_add_r1_rotation_member.up.sql`, `internal/rota/engine.go:735-741`). A roster
change is now a no-op for the rotation. Measured: the longest run is 1 at every team size, and no
member waits longer than their fair spacing.

### 3. A departing member's departure lands unevenly — **fixed in v0.46.3**

**Mechanism (before).** The modulus change plus the slot shift. The member whose slot the change
passed over waited twice their new fair spacing (measured: Alice waited 8 business days for her next
day in a four-person team whose fair spacing is 4).

**Cost (before).** One member ate the whole cost of the departure; the others were unaffected.

**Fix.** The same member anchor: the rotation continues from the person who was on duty, in the
current list, so nobody is skipped over. Measured: every member waits exactly their fair spacing,
at every team size.

### 4. Refilling a hole after a member deletion scrambles the local pattern — **half fixed in v0.46.6**

**Mechanism.** `RegenerateSchedule` and the gap-fill both re-derive deleted days by walking
backwards from the anchor. The anchor's date also moved backwards
(`internal/rota/engine.go`, `advanceR1RotationState`).

**Cost.** Two pairs of consecutive HAT days appeared in the measured example, and the anchor ended
up three days earlier than it started. The totals stayed fair.

**Fixed in v0.46.6, in part.** The anchor no longer moves backwards
(`internal/rota/r1_anchor_test.go`), and the scenario is now in the fairness harness (`hole`,
measured at every team size). The refilled days keep the rota fair: the rostered days stay within
a spread of two, and nobody waits longer than their share.

**What is left.** A refilled day can still land next to a day the same member already had — one
pair of consecutive duty days, at every team size. The days around the hole were written before the
team changed, so their phase and the rotation's no longer agree, and in a small team there is no
member who is free on both sides of the gap. The alternative — filling the gap with whoever is free
rather than with the rotation's member — was measured and rejected: it moves the imbalance from one
pair of days to one colleague doing a third more days than the rest.

### 5. A day with no possible cover leaves the absent member as the person on duty — **fixed in v0.46.6**

**Mechanism.** `findCover` returns an error when every member is on leave, and both callers then
write no cover. The rota keeps the assignment, so the absence of a cover row is the only signal.

**Fixed in v0.46.6.** The dashboard reads that signal: the banner says "Nobody is covering", the
day's column says "no cover", and the calendar event says "HAT day (nobody — no cover found)"
instead of naming the absent member (`internal/web/dashboard_data.go`,
`internal/calendar/presence.go`).

### 6. The order of leave processing changes the cover split — **fixed in v0.46.6**

**Mechanism.** The R2 anchor is a single shared row, so each leave reads whatever the previous one
left there.

**Cost.** Two colleagues could end up with wildly different shares of the same leave, decided by
request order rather than by the rota.

**Fixed in v0.46.6.** The leave-change path now walks every active leave, in start-date order and
then by member, from a clean cursor, and writes the covers that walk produces. The same two leave
requests, processed in either order, produce the same covers
(`internal/rota/cover_order_test.go`).

---

## How to check it yourself

### Against a live database

The `date` column stores RFC3339 **text** (`2024-01-15T00:00:00Z`), so `date = '2024-01-15'`
matches **nothing** — use `substr(date, 1, 10)`, or compare against a range of ISO dates (which
sort correctly). Measured: 0 rows for the equality, 1 row for the `substr` form.

```sh
sqlite3 support_rota.db
```

**The rotation state** — the two anchors:

```sql
SELECT * FROM r1_rotation_state;       -- last_date, last_index  (R1: the rostered HAT)
SELECT * FROM cover_rotation_state;    -- last_date, last_index  (R2: the last actual cover)
                                     -- plus last_reassign_date / last_reassign_index (bookkeeping only)
```

Careful: a `support_rota.db` in the working directory may predate migration `000030`. That file is
gitignored (`.gitignore:21`), not part of the repository, but it can still be an old one: its
`r1_rotation_state` table then still has the old keyless shape, so `SELECT *` returns one row per
generated day instead of one row. Migrations run automatically when the app starts
(`internal/database/db.go:115-118`); once they have, the table holds exactly one row and the app
reads it with `WHERE id = 1` (`internal/database/sqlc/queries/r1_rotation_state.sql:13-15`).

**HAT days per member** over a window (the cover wins if there is one, else the original):

```sql
WITH days AS (
  SELECT substr(a.date,1,10) AS d,
         COALESCE(
           (SELECT c.member_id FROM rota_assignments c
             WHERE substr(c.date,1,10) = substr(a.date,1,10) AND c.is_cover = 1),
           a.member_id) AS hat_id
  FROM rota_assignments a
  WHERE a.is_cover = 0 AND substr(a.date,1,10) BETWEEN '2026-01-01' AND '2026-12-31'
)
SELECT tm.name, COUNT(*) AS hat_days
FROM days JOIN team_members tm ON tm.id = days.hat_id
GROUP BY tm.name ORDER BY hat_days DESC, tm.name;
```

A spread of more than one here means the roster changed inside the window (see *Roster changes*) or
the window is not a whole number of cycles.

**Cover days per member** — this is where the frozen rotation shows up:

```sql
SELECT tm.name, COUNT(*) AS cover_days
FROM rota_assignments a JOIN team_members tm ON tm.id = a.member_id
WHERE a.is_cover = 1 AND substr(a.date,1,10) BETWEEN '2026-03-01' AND '2026-03-31'
GROUP BY tm.name ORDER BY cover_days DESC, tm.name;
```

One name at the top and zeroes underneath is the frozen rotation (finding 1). Compare the cover
dates to the leave dates to see the spacing:

```sql
SELECT substr(a.date,1,10) AS cover_day,
       (SELECT substr(l.start_date,1,10) FROM leave_records l
         WHERE substr(l.start_date,1,10) <= substr(a.date,1,10)
           AND substr(l.end_date,1,10)   >= substr(a.date,1,10)) AS leave_day
FROM rota_assignments a
WHERE a.is_cover = 1 AND substr(a.date,1,10) BETWEEN '2026-03-01' AND '2026-03-31'
ORDER BY cover_day;
```

If the gap between consecutive cover days is a multiple of the team size, the rotation is frozen.

**Consecutive HAT days** for one member (the rota only has rows on business days, so numbering the
rows per member counts business days):

```sql
WITH days AS (
  SELECT substr(a.date,1,10) AS d,
         COALESCE(
           (SELECT c.member_id FROM rota_assignments c
             WHERE substr(c.date,1,10) = substr(a.date,1,10) AND c.is_cover = 1),
           a.member_id) AS hat_id
  FROM rota_assignments a
  WHERE a.is_cover = 0 AND substr(a.date,1,10) BETWEEN '2026-01-01' AND '2026-12-31'
),
numbered AS (
  SELECT hat_id, d, ROW_NUMBER() OVER (PARTITION BY hat_id ORDER BY d) AS n FROM days
),
gaps AS (
  SELECT hat_id, d, n - LAG(n) OVER (PARTITION BY hat_id ORDER BY d) AS business_days_since_last
  FROM numbered
)
SELECT tm.name, g.hat_id, g.d, g.business_days_since_last
FROM gaps g JOIN team_members tm ON tm.id = g.hat_id
WHERE g.business_days_since_last IS NOT NULL AND g.business_days_since_last > 1
ORDER BY g.d;
```

A `business_days_since_last` of 1 is a member on duty two business days running — a roster-change
artefact (findings 2 and 4), not a rotation fault.

### The tests that pin the behaviour

```sh
go test ./internal/rota/ -v
```

The ones that matter for fairness:

| Test | What it pins |
| --- | --- |
| `internal/rota/r1_anchor_test.go:23-51` | the R1 anchor is the last date written, and the table holds one row |
| `internal/rota/regenerate_test.go:13-73` | regeneration preserves the rotation anchor |
| `internal/rota/cover_fair_test.go:14-119` | the cover rotation advances across leaves instead of always picking the same person |
| `internal/rota/r2_actual_cover_test.go:42-123` | the R2 anchor records the *actual* cover, so two consecutive covers are different people |
| `internal/rota/cover_fairness_test.go:30-79` | a year of random leave keeps the HAT spread within 10 days (tolerance: 4% of the year) |
| `internal/rota/consecutive_hat_test.go:22-60` | no more than two consecutive HAT days when two of four members are on leave |
| `internal/rota/reassign_keeps_cover_test.go:59-98` | a re-deploy does not re-point a cover that can still serve |
| `internal/rota/reassign_keeps_cover_test.go:103-146` | a cover that cannot serve **is** re-pointed |
| `internal/rota/idempotency_test.go:17-50` | re-running the leave handler produces the same covers |
| `internal/rota/cover_rotation_stuck_test.go:26-111` | the old DB-anchored "stuck" rotation cannot come back |
| `internal/rota/fairness_harness_test.go` | the fairness harness: seven scenarios at nine team sizes, their numbers pinned in `internal/rota/testdata/fairness_team*.txt` |

`internal/rota/cover_fairness_test.go` is the closest thing to a fairness regression suite, and its
tolerance (a spread of 10 days over a year) is loose enough that the frozen-rotation failure in
finding 1 would not trip it — the cover distribution is not asserted at all.

### Reproducing the measurements in this document

The numbers above are reproduced by the fairness harness, which is committed:

```sh
go test ./internal/rota/ -run TestFairnessReport -v      # the report, scenario by scenario
go test ./internal/rota/ -run TestFairnessScenarios -v   # the same, against pinned numbers
go test ./internal/rota/ -run TestFairness -update        # accept new numbers after a change
go test ./internal/rota/ -bench . -benchmem               # the cost of generating a year
```

`internal/rota/fairness_harness_test.go` measures seven scenarios — a steady team, a team with
holidays in the window, a team that grows, one that shrinks, one that churns, one where members
take leave week by week, and one where a member is away for a month — at nine team sizes (2, 3, 4,
5, 6, 8, 10, 12, 13), and pins the numbers in `internal/rota/testdata/fairness_team*.txt`.

The sizes matter: the rota is a slot list modulo the team size and so is the cover rotation, so a
rotation that freezes at one size rotates at another. In the long-leave scenario the duty spread
is 4 at thirteen members, 8 at five and 14 at three: the smaller the team, the more of a
colleague's absence one person carries.

A change to the rotation algorithm shows up as a diff in the report, and the invariants fail with
a sentence saying what got worse:

```
segment 2024-01-01..2024-12-31 is not fair: min 49, max 52, spread 3, fair share 50.4
somebody was on duty 2 working days in a row
somebody went 7 working days without being on duty
```

Two of the scenarios in this document are not in the harness yet: a member deleted with the gaps
refilled (finding 4) and the re-deploy path (`ReassignCovers` run three times). The probe shape for
those is:

```go
// in package rota (a *_test.go file)
db, cleanup := setupTestDB(t)                       // internal/rota/engine_test.go:14
defer cleanup()
ctx := context.Background()
for _, n := range []string{"Alice", "Bob", "Carol", "Dave", "Erin"} {
    _, err := db.AddTeamMember(ctx, n, n+"@example.com", nil)
    require.NoError(t, err)
}
engine := NewEngine(db)
require.NoError(t, engine.GenerateSchedule(ctx, time.Date(2024,1,1,0,0,0,0,time.UTC),
                                                time.Date(2024,12,31,0,0,0,0,time.UTC)))
// then read the assignments back with db.GetAssignmentsByDate and count
```
