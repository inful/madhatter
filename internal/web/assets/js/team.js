// Team page edit modal — opens / closes the admin edit-team-member
// modal and wires the Esc-to-close listener.
//
// Why an external file: the page's strict CSP (`script-src 'self'`)
// blocks inline <script> blocks. Vendoring the script under /static/
// alongside the other third-party assets (htmx, bulma, fontawesome)
// is the supported way to run page-specific JS — see
// security_headers.go.
//
// Behaviour:
//   - showEditModal fills the modal form with the row's id / name /
//     email and flips it visible (Bulma .is-active class).
//   - closeEditModal hides the modal.
//   - One Esc listener is attached at module-load time and guarded by
//     a window-scoped flag so re-renders don't stack duplicate
//     handlers.
//
// The functions stay private to this file: the page's buttons carry
// the data-edit-team attribute and the delegated listener below
// calls them. Nothing outside this file calls them, so they are not
// published on window.
(function () {
    function showEditModal(id, name, email, birthdate) {
        var modal = document.getElementById('editModal');
        var form = document.getElementById('editForm');
        var nameInput = document.getElementById('editName');
        var emailInput = document.getElementById('editEmail');
        var birthdateInput = document.getElementById('editBirthdate');

        form.action = '/team/' + id + '/edit';
        nameInput.value = name;
        emailInput.value = email;
        // Birthdate may be empty (member hasn't shared one);
        // the date input clears itself when assigned ''.
        birthdateInput.value = birthdate || '';

        modal.classList.add('is-active');
    }

    function closeEditModal() {
        var modal = document.getElementById('editModal');
        if (modal) {
            modal.classList.remove('is-active');
        }
    }

    // Delegated handler for the data-edit-team action — the per-row
    // Edit button carries the row's id/name/email/birthdate as data-*
    // attrs (the CSP-safe replacement for the old onclick='...'
    // attribute, which the page's strict script-src CSP blocks).
    document.addEventListener('click', function (event) {
        var target = event.target.closest('[data-edit-team]');
        if (!target) {
            return;
        }
        showEditModal(
            target.dataset.id,
            target.dataset.name,
            target.dataset.email,
            target.dataset.birthdate
        );
    });

    if (!window._teamEditModalEscListener) {
        window._teamEditModalEscListener = function (event) {
            if (event.key === 'Escape') {
                closeEditModal();
            }
        };
        document.addEventListener('keydown', window._teamEditModalEscListener);
    }
})();
