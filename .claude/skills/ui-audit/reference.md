# What to look for

The catalogue, one section per axis. Each entry says what to look for, the
case that proves it, and the smallest fix that would work.

The probe measures some of these and cannot measure others. Where a number
is available, quote it; where it is not, describe the case so someone else
could check it.

## Readability

**Contrast.** WCAG AA: 4.5:1 for normal text, 3:1 for large text (24px, or
18.66px bold). The probe measures this against the background composited
behind the text.

- *Look for:* a label that is technically present and technically invisible.
- *Case:* "the quota card's remaining figure is 2.1:1 on white at 32px".
- *Fix:* paint it in a colour that clears the threshold. The app's own
  palette has colours that do.
- *Careful:* over a gradient the probe reports the worst case across the
  gradient. Confirm it against the screenshot. The banner in the card header
  is a gradient; a short label at its light end reads fine.

**Type size.** Nothing under 12px. The probe reports it.

- *Look for:* counts, labels and captions that are technically legible and
  practically not.
- *Case:* "the leave chart's column labels are 10.5px".
- *Fix:* 0.75rem, which is 12px.

**The measure.** How many characters a line of prose runs to. Over about 90
is a line the eye loses. The probe measures paragraphs of 200 characters or
more.

- *Look for:* a paragraph that has to be read twice to find the next line.
- *Case:* "the user guide's paragraphs run to 150 characters a line".
- *Fix:* cap the column the prose sits in.

## Alignment

**Things that should share an edge.** The page title, the cards and the
user's menu should start at the same left edge.

- *Look for:* a title that sits further left than the card under it, or
  further right.
- *Case:* "the page title starts at the panel's edge while the cards below
  it are inset 48px".
- *Fix:* the same container for both.

**A control that belongs to another control.** A button next to an input
should be on the input's row.

- *Look for:* a filter button a row above the field it filters.
- *Case:* "the 'Show' button on the swaps page sits level with the field's
  label, not with the date input".
- *Fix:* put them in the same flex row, or align them.

**The same thing styled differently on two pages.** The same button, the
same tag, the same badge.

- *Look for:* the primary action on one page in one colour and on another
  page in another.
- *Case:* "the WFH page's primary button is turquoise and the team page's is
  the app's indigo".
- *Fix:* one rule for the button, not one per page.

## Overflow

**Content past the edge of the card it belongs to.** The probe reports it.

- *Look for:* a button that hangs over the card's right edge onto the page
  behind it.
- *Case:* "the 'Mark on-site' button ends 76px past the card's edge".
- *Fix:* let the row wrap, or make the control shrink.

**Content past the edge of the window.** The probe reports it, and the page
must not scroll sideways.

- *Look for:* a table wider than the screen with no way to reach its last
  column.
- *Fix:* a scroll container around it, with a visible scrollbar — the
  overlay scrollbar macOS draws is two pixels and only appears while you
  are scrolling.

**Content cut in half.** A cell or a badge sliced by the edge of its box.

- *Look for:* the last column of a table ending mid-word.
- *Fix:* the same as above, plus a shadow at the edge so the cut reads as
  "there is more" rather than "this is broken".

## Space

**A page using a third of the width it has.**

- *Look for:* a wide window with a narrow column in the middle.
- *Case:* "the content column is 900px in a 1400px window".
- *Fix:* widen the column — but check the prose's measure afterwards, or the
  paragraphs get worse.

**Figures that belong together but do not.**

- *Look for:* three numbers at opposite ends of a card.
- *Case:* "the quota card's period, used and remaining counts are 700px
  apart".
- *Fix:* bound the row they sit in.

**A card that is mostly empty.**

- *Look for:* a card whose contents are spread to its edges, so it reads as
  two half-empty boxes rather than one card with three figures.

## Colour

**One palette or several.** The app should read as one thing.

- *Look for:* a hue that belongs to no other page — a turquoise button on
  an indigo app.

**A colour that means one thing here and another there.** Green usually
means "approved" or "free"; a green that means "sort order" somewhere
breaks that.

**State carried by colour alone.** A red badge and a green badge are the
same shape; without a word or an icon they are a guess.

- *Fix:* put the word in the badge.

**A gradient that fights the text on it.** The card headers carry one.
White text on the light end of the old gradient was 3.66:1.

## Behaviour

**Focus rings.** Every control that can be reached by keyboard must show
where it is.

- *Look for:* a control that loses its outline when it is focused.
- *Case:* "the nav links have no visible focus ring".

**Targets big enough to hit.** 24×24 at least; 44×44 is the comfortable
figure on a phone. The probe reports the small ones.

- *Look for:* a 16px icon button next to a 40px one.

**The navigation on a narrow screen.** It collapses behind a Menu button
under 768px — that button has to work, and the menu has to be reachable.

**Empty states.** What the page says when there is nothing to show.

- *Look for:* a blank area, or an error where there should be an
  explanation.
- *Fix:* say what will make it appear.
