# Interface review

A visual pass over every page madhatter renders, in a browser, with a seeded team of eight, a
week of leave, WFH days and six requests in every status. Two viewports: 1440×1000 and 390×844.

The pages: dashboard (`/`), request leave (`/leave/report`), leave management (`/leave/manage`),
leave planning board (`/leave/planning`), leave requests (`/leave/requests`), the approval queue
(`/admin/leave/queue`), work from home (`/wfh`), manage WFH (`/admin/wfh`), HAT day swaps
(`/swaps`), calendar subscriptions (`/calendar`), team management (`/team`), the user guide
(`/help`), and the schedule generator (`/schedule/generate`).

## The short version

The app is a set of competent pages that do not add up to an application. There is no navigation:
the whole of madhatter lives in one "Quick Actions" dropdown, so there is no sense of place, no way
to mark the current page, and no way to know that a leave request is waiting for a decision. Leave —
the domain the app is about — is spread over three pages that overlap, and the newest one (the
Gantt) is rendered twice with two sets of controls. The mobile layout works on the simple pages and
breaks on the new one.

Nothing here is broken. The problems are structural: too many surfaces for the same job, no
information architecture, and two status vocabularies for one domain.

## What works

- **The schedule matrix on the dashboard** is the strongest thing here. It answers "who is on call
  today, this week and next week" at a glance, the sticky member column holds while the days
  scroll, and it degrades to per-member cards on a phone.
- **The empty states are honest.** "No support today" on the dashboard, "No incoming swap
  requests" on the swaps page: the app says what it has and does not have.
- **The quota card on the WFH page** states the period, the used days and the remaining days in
  one glance, with the request button where the eye lands.
- **The tables are properly marked up**: captions for screen readers, scoped headers, and the
  scroll container is keyboard reachable and named.
- **The tone is consistent.** Every page has the same header, the same "← Dashboard" link, the same
  card shapes. Nothing looks foreign.

## Findings by page

| Page | What I saw |
| --- | --- |
| Dashboard | The "No support today" header is washed out: the card header is translucent, so the Christmas gradient shows through the text. The matrix below it starts while the header is still finishing its text. |
| Dashboard | A "Weekend" line with an "Off" switch. The switch has no label that says what it turns off. |
| Leave requests | The Gantt's card header breaks on a phone: "Leave at a glance" wraps to three lines, and the Day/Week/Month/Quarter buttons overflow the card, so "Quarter" is cut off. |
| Leave requests | The zoom level is a query parameter, so the requests page and the queue each remember their own — moving between them resets the zoom. |
| Approval queue | The same Gantt, with its own zoom buttons, on a page that otherwise lists the pending requests as cards. Two controls for one chart. |
| Leave management | Three "Withdraw" buttons in a row with no labels. Which one withdraws which request is not visible until you read each row. |
| WFH page | The empty state is a green notification. Green reads as success; "you have no requests yet" is not a success. |
| Calendar | Outlook, Google, Apple and "Copy URL" appear twice — once for the existing subscriptions, once for adding one. Four identical buttons, two meanings. |
| Team | Every member row carries a form with "Save WFH Days" and a bare "Save". Two saves, no labels. |
| Swaps | The incoming-swap inbox is also a page of its own at `/wfh/swap/inbox`, with the same content as the section on `/swaps`. |
| Everywhere | One dropdown carries the entire application. The admin pages and the member pages live in two lists that share the label "Quick Actions". |
| Everywhere | The dropdown uses `role="menu"` and `role="menuitem"` for what are ordinary navigation links, and no link is marked as the current page. |

## Missing functionality

- **A badge on the leave queue.** The swaps entry in the menu carries a count of pending swaps;
  the "Approve Leave" entry carries nothing. An admin has no way to know a request is waiting
  without visiting the queue.
- **"Which of these are mine?"** The requests page shows every request from every member and
  marks none of them as the reader's own. A member looking for their own request has to read the
  names down the table.
- **A way back into the app from a deep page.** Every page has a "← Dashboard" link, which is fine,
  but there is no way to get from the queue to the requests page, or from the board to the list.
- **A next-step hint on an empty board.** The planning board for a month with no leave has no
  guidance; a new team sees a grid of "on site" chips and no explanation of what to do with it.
- **Search or filter on the team page.** With a dozen members the page is a wall of forms.

## Confusing functionality

- **Three places answer "who is away".** The planning board (a month at a time), the requests page
  (a Gantt over the horizon plus a table) and the approval queue (a Gantt plus cards). The board is
  the one people are pointed at, but it answers a month at a time; the Gantt answers the whole
  horizon but only appears on the two newest pages.
- **One label, two menus.** "Quick Actions" is both the admin list and the member list. The
  entries differ, so muscle memory lands on the wrong one.
- **Three status vocabularies for one domain.** The dashboard says "On-site / HAT / Away / WFH".
  The leave pages say "Waiting for an admin / Approved / Declined / Withdrawn". The WFH pages say
  "pending / approved / denied / withdrawn". They are different words for the same states, and a
  user has to learn three.
- **The danger next to the ordinary.** "Someone Called In Sick" creates leave for another person,
  and it sits in the same dropdown as "Leave", one line apart, with no warning.
- **The Gantt's numbers are unlabelled.** The header of each week column shows a number (the
  on-site headcount) and a second number (how many requests are waiting), both bare. The legend
  explains the bars but not the numbers.
- **The two "save" buttons on the team page** and the three unlabelled "Withdraw" buttons are
  actions whose target is only discoverable by reading the row.

## Duplicated functionality

- **The Gantt, rendered twice.** `/leave/requests` and `/admin/leave/queue` each build the same
  chart, each with its own zoom control, each showing the same bars. The queue adds the approve
  and decline cards under it.
- **The swap inbox, twice.** `/swaps` has an "Incoming Swap Requests" section; `/wfh/swap/inbox`
  is a page with the same content and a different URL.
- **The calendar subscription buttons, twice.** Identical Outlook, Google, Apple and "Copy URL"
  buttons for the existing subscriptions and for adding a new one.
- **The rota, twice.** The dashboard matrix shows the next fortnight; the planning board shows
  the same information for a month, with the same day states under different names.

## Recommendations, in order

**Now — cheap, and they fix the confusion**

1. **Mark the current page** in the menu (`aria-current="page"`) and split the menu in two with
   honest labels: "You" and "Admin". Drop `role="menu"` from the lists: they are navigation links,
   and the menu role takes them out of the Tab order and adds arrow-key behaviour they do not need.
2. **Put a count on the leave queue** in the menu, the way the swaps entry has one.
3. **Label the Gantt's week numbers** — "9 on site" and "1 waiting" — instead of two bare numbers
   per column.
4. **Name the buttons** on the leave management and team pages: "Withdraw leave", "Save recurring
   WFH days", "Save member".
5. **Fix the Gantt's header on a phone**: the title and the zoom control need to stack, and the
   zoom buttons need to fit inside the card.
6. **Use a neutral colour for empty states.** Green says "done"; an empty list is not done, it is
   empty.

**Next — the structural work**

7. **Give the leave domain one home.** The board, the requests list and the queue are three views
   of one thing. Either fold the board into the requests page as a "month" zoom level of the same
   Gantt, or drop the board and keep the Gantt. Two surfaces with one set of controls beat three
   with two.
8. **Share the zoom level** between the pages that show the same chart — a cookie, or the same
   parameter name, so a user who zooms to "month" keeps it.
9. **Merge the calendar's two button rows** into one list of subscriptions, each with its own
   actions, and one "Add subscription" section below.
10. **Redirect `/wfh/swap/inbox` to `/swaps`** — one feature, one URL.
11. **Pick one vocabulary for the states** and use it on every page. "On call", "Away", "Working
    from home", "Waiting for a decision" would cover the dashboard, the leave pages and the WFH
    pages.

**Later — the bigger swings**

12. **Replace the dropdown with real navigation.** A single bar with the four things a user comes
    back for (dashboard, my leave, my swaps, help) and an "Admin" section would make the
    application's shape legible on the first screen.
13. **A "my leave" view.** Most visits are about the reader's own leave, not the team's. The
    requests page should have the reader's own requests first, and everything else after.
14. **An onboarding state for a new team.** The dashboard of a team with no leave, no WFH and no
    rota says nothing about what to do next. Three lines and a link would do.

## What I did not check

- **Screen readers.** The markup is sound in the places I looked (captions, scopes, labelled
  controls), but I did not run a screen reader over any page.
- **Colour contrast in every state.** I flagged the washed-out dashboard header from the
  screenshot; the rest of the palette I did not measure.
- **Keyboard paths.** I did not tab through a page; the dropdown's `role="menu"` is a known
  keyboard trap and I flagged it from the markup rather than from the keyboard.
- **The API and the calendar feed.** Out of scope: this review is the web interface.
- **Print.** No page declares a print stylesheet, and the matrix is a wide table; I did not print
  one.
