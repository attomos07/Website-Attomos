/* ============================================================
   admin-shell.js — userbar y cierre de sesión del admin.
   El sidebar usa el mismo sidebar.js del cliente; aquí solo va
   lo que cambia en el admin: el menú de la cuenta y el logout
   (/admin/api/logout en lugar de /api/logout).
   ============================================================ */

(function () {
    const avatar = document.getElementById('userAvatar');
    const dropdown = document.getElementById('userDropdown');
    const controlBar = document.querySelector('.control-bar');

    // ── Menú de la cuenta: hover en escritorio, toque en táctil ──
    if (avatar && dropdown) {
        let closeTimer = null;
        const setOpen = (open) => {
            clearTimeout(closeTimer);
            dropdown.classList.toggle('is-open', open);
            if (controlBar) controlBar.classList.toggle('menu-open', open);
            avatar.setAttribute('aria-expanded', open ? 'true' : 'false');
        };
        const isOpen = () => dropdown.classList.contains('is-open');
        const canHover = window.matchMedia('(hover: hover)').matches;

        if (canHover) {
            [avatar, dropdown].forEach((el) => {
                el.addEventListener('mouseenter', () => setOpen(true));
                el.addEventListener('mouseleave', () => { closeTimer = setTimeout(() => setOpen(false), 180); });
            });
        }
        avatar.addEventListener('click', (e) => { e.stopPropagation(); setOpen(!isOpen()); });
        avatar.addEventListener('keydown', (e) => {
            if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); setOpen(!isOpen()); }
            if (e.key === 'Escape') setOpen(false);
        });
        document.addEventListener('click', (e) => {
            if (isOpen() && !dropdown.contains(e.target) && !avatar.contains(e.target)) setOpen(false);
        });
        document.addEventListener('keydown', (e) => { if (e.key === 'Escape') setOpen(false); });
    }

    const logo = document.getElementById('logoContainer');
    if (logo) logo.addEventListener('click', () => { window.location.href = '/admin/database-admin'; });

    // ── Cerrar sesión ──
    async function logout() {
        try {
            await fetch('/admin/api/logout', { method: 'POST', credentials: 'include' });
        } finally {
            window.location.href = '/admin/login';
        }
    }
    ['adminLogoutBtn', 'adminLogoutMenuBtn'].forEach((id) => {
        const btn = document.getElementById(id);
        if (btn) btn.addEventListener('click', logout);
    });
})();