// The navigation — a bar on a wide screen, a popover on a narrow one,
// plus the Admin popover inside it.
//
// Each disclosure is a button that toggles its panel and reports its
// state with aria-expanded. The panels hold ordinary navigation links,
// so this is a disclosure, not a menu: no aria-haspopup, no
// role="menu".
//
// Loaded from base.html so the navigation is available on every
// authenticated page (the bar lives in base.html's global_user_menu
// template). Despite the file name, this is no longer
// dashboard-specific — it is the global navigation component.
//
// Why an external file: the page's strict CSP (`script-src 'self'`)
// blocks inline <script> blocks. Vendoring the script under /static/
// alongside the other third-party assets (htmx, bulma, fontawesome)
// is the supported way to run page-specific JS — see
// security_headers.go.
//
// Behaviour:
//   - Click a trigger → toggle open/closed. stopPropagation keeps the
//     document-level close handler from immediately closing the panel the
//     click just opened.
//   - Click anywhere outside the panel → close.
//   - Press Escape → close. The window-scoped flag matches the pattern
//     used by leave-management.js's modal Esc listener so duplicate Esc
//     handlers don't stack if the page is ever re-rendered via HTMX.
(function () {
    // The script is loaded from base.html <head>, so when this IIFE
    // runs the body hasn't been parsed yet and the navigation elements
    // don't exist. Wrap the lookup in DOMContentLoaded so the IIFE
    // bails cleanly on pages that have no user card (login screen)
    // and runs after the DOM is ready on every authenticated page.
    // The flag exposed on window is also how common.js's delegated
    // listeners pattern works — that one happens to work in head
    // because it uses delegation and never touches a specific element.
    function init() {
        var groups = [];

        function wire(wrapperId, toggleId) {
            var wrapper = document.getElementById(wrapperId);
            var toggle = document.getElementById(toggleId);
            if (!wrapper || !toggle) {
                return;
            }
            groups.push({ wrapper: wrapper, toggle: toggle });
        }

        // The bar itself (the popover on a narrow screen).
        wire('appNav', 'appNavToggle');
        // The admin section inside it.
        wire('appNavAdmin', 'appNavAdminToggle');

        if (!groups.length) {
            return;
        }

        function setOpen(group, open) {
            group.wrapper.classList.toggle('is-active', open);
            group.toggle.setAttribute('aria-expanded', open ? 'true' : 'false');
        }

        groups.forEach(function (group) {
            group.toggle.addEventListener('click', function (event) {
                event.stopPropagation();
                setOpen(group, !group.wrapper.classList.contains('is-active'));
            });
        });

        document.addEventListener('click', function (event) {
            groups.forEach(function (group) {
                if (!group.wrapper.contains(event.target)) {
                    setOpen(group, false);
                }
            });
        });

        if (!window._appNavEscListener) {
            window._appNavEscListener = function (event) {
                if (event.key === 'Escape') {
                    groups.forEach(function (group) {
                        setOpen(group, false);
                    });
                }
            };
            document.addEventListener('keydown', window._appNavEscListener);
        }
    }

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', init);
    } else {
        init();
    }
})();
