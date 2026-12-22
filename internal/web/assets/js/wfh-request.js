// WFH request form — the quota banner and the Submit button.
//
// The form's date input decides which quota period the request falls
// in. Both period banners are rendered server-side (the current one
// and the next one) and this script swaps which of them is visible,
// so the banner always describes the period the user is asking for.
//
// The Submit button renders disabled when the server knows the date
// is a holiday or a weekend — the server-side rule is the
// authoritative one. This script is what re-enables it when the user
// picks a working day, and what disables it again when the period's
// quota is used up.
//
// Why an external file: the page's strict CSP (`script-src 'self'`)
// blocks inline <script> blocks. The script used to live inline in
// wfh_request.html, where the browser refused to run it: the Submit
// button stayed grey for ever and the next-period banner never
// appeared. Vendoring the script under /static/ alongside the other
// page scripts is the supported way to run it — see
// security_headers.go.
//
// Loaded from the end of the page (the template's scripts block), so
// the form's elements are already parsed when this runs.
(function () {
    var dateInput = document.getElementById('date');
    var submit = document.getElementById('wfh-submit');
    var help = document.getElementById('wfh-disabled-help');
    if (!dateInput || !submit || !help) {
        return;
    }

    var banners = Array.prototype.slice.call(document.querySelectorAll('.wfh-period-banner'));
    var todayPeriod = document.getElementById('wfh-period-today');
    var nextPeriod = document.getElementById('wfh-period-next');

    function bannerFor(date) {
        if (!date) {
            return null;
        }
        if (todayPeriod && todayPeriod.dataset.periodEnd >= date &&
            todayPeriod.dataset.periodStart <= date) {
            return todayPeriod;
        }
        // The period's last day belongs to it: the quota period ends
        // on periodEnd (it is inclusive), so the test has to be >=.
        // With > the last day of the next period matched neither
        // banner, and the button kept its old state.
        if (nextPeriod && nextPeriod.dataset.periodStart <= date &&
            nextPeriod.dataset.periodEnd >= date) {
            return nextPeriod;
        }
        return null;
    }

    function apply(date) {
        banners.forEach(function (banner) {
            banner.classList.remove('is-active');
        });
        var banner = bannerFor(date);
        if (banner) {
            banner.classList.add('is-active');
            var remaining = parseInt(banner.dataset.remaining, 10);
            submit.disabled = remaining <= 0;
            if (remaining <= 0) {
                help.textContent = 'You have used your full quota for this period (' +
                    banner.dataset.periodStart + ' – ' + banner.dataset.periodEnd +
                    '). Pick a date in a later period or ask an admin to override.';
            } else {
                help.textContent = '';
            }
        } else {
            // Date is outside both the current and next period
            // (e.g. 2+ periods out, or before today). bannerFor
            // returns null, so without this default branch the
            // submit button would stay stuck in its server-rendered
            // state. The server-side CheckQuota is the
            // authoritative guard for actual quota exhaustion;
            // default to enabled here so the form is usable for
            // dates beyond the next period.
            submit.disabled = false;
            help.textContent = '';
        }
    }

    dateInput.addEventListener('change', function () {
        apply(this.value);
    });
    // Also pre-apply on initial load so a deep-link ?date=… picks
    // the right banner; renderWFHRequestFormAt sets .SelectedDate
    // into the input value before this script runs.
    apply(dateInput.value);
})();
