/* ============================================================
   vertical-plans.js — Index → "Software para tu giro"
   - Cambia de giro con el control segmentado.
   - Abre el detalle de cada característica con el botón +.
   - "Empezar ahora": con sesión va directo a pagar el plan;
     sin sesión manda a crear la cuenta.
   - Anima la sección al entrar en pantalla.
   ============================================================ */

(function () {
    const section = document.getElementById('planes-giro');
    if (!section) return;

    // ── Giros ───────────────────────────────────────────
    const tabs = section.querySelectorAll('.vp-tab');
    const panes = section.querySelectorAll('.vp-pane');

    function show(slug) {
        tabs.forEach((t) => {
            const on = t.dataset.slug === slug;
            t.classList.toggle('active', on);
            t.setAttribute('aria-selected', on ? 'true' : 'false');
        });
        panes.forEach((p) => p.classList.toggle('active', p.dataset.slug === slug));
        if (seen) loadVideos();
    }

    // ── Video de YouTube en la PC ───────────────────────
    // El iframe se crea hasta que la sección está a la vista (y solo el del
    // giro activo), así no se carga YouTube a quien no llega a esta parte.
    let seen = false;
    function loadVideos() {
        section.querySelectorAll('.vp-pane.active .vp-video:not(.is-loaded)').forEach((box) => {
            const id = box.dataset.videoId;
            if (!/^[A-Za-z0-9_-]{11}$/.test(id || '')) return;
            const params = new URLSearchParams({
                autoplay: '1', mute: '1', loop: '1', playlist: id,
                playsinline: '1', rel: '0', modestbranding: '1',
            });
            const iframe = document.createElement('iframe');
            iframe.src = `https://www.youtube-nocookie.com/embed/${id}?${params}`;
            iframe.title = box.dataset.title || 'Video';
            iframe.allow = 'autoplay; encrypted-media; picture-in-picture; fullscreen';
            iframe.allowFullscreen = true;
            iframe.loading = 'lazy';
            iframe.referrerPolicy = 'strict-origin-when-cross-origin';
            box.appendChild(iframe);
            box.classList.add('is-loaded');
        });
    }

    tabs.forEach((t) => t.addEventListener('click', () => show(t.dataset.slug)));

    // Con un solo giro, la pestaña sola sobra.
    if (tabs.length < 2) {
        const bar = section.querySelector('.vp-tabs');
        if (bar) bar.style.display = 'none';
    }

    // ── Detalle de cada característica (+) ──────────────
    section.querySelectorAll('button.vp-feature-head').forEach((btn) => {
        btn.addEventListener('click', () => {
            const body = document.getElementById(btn.getAttribute('aria-controls'));
            if (!body) return;
            const open = btn.getAttribute('aria-expanded') !== 'true';
            btn.setAttribute('aria-expanded', open ? 'true' : 'false');
            body.hidden = !open;
            body.classList.toggle('is-open', open);
            const sr = btn.querySelector('.vp-sr');
            if (sr) sr.textContent = open ? 'Ocultar detalle' : 'Ver detalle';
        });
    });

    // ── Empezar ahora ───────────────────────────────────
    // Se revisa la sesión una sola vez, al primer clic.
    let sessionPromise = null;
    function hasSession() {
        if (!sessionPromise) {
            sessionPromise = fetch('/api/me', { credentials: 'include' })
                .then((r) => r.ok)
                .catch(() => false);
        }
        return sessionPromise;
    }

    section.querySelectorAll('[data-checkout]').forEach((link) => {
        link.addEventListener('click', async (e) => {
            e.preventDefault();
            const checkoutUrl = link.dataset.checkout;
            link.classList.add('is-loading');
            const logged = await hasSession();
            if (logged) { window.location.href = checkoutUrl; return; }
            // Sin sesión: al terminar el registro (o login, o Google) vuelve a este pago
            try { sessionStorage.setItem('attomosNext', checkoutUrl); } catch (_) {}
            window.location.href = `/register?next=${encodeURIComponent(checkoutUrl)}`;
        });
    });

    // ── Entrada suave ───────────────────────────────────
    const reduce = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    if (!('IntersectionObserver' in window)) { seen = true; loadVideos(); return; }
    if (reduce) {
        const vio = new IntersectionObserver((entries) => {
            if (entries.some((e) => e.isIntersecting)) { seen = true; loadVideos(); vio.disconnect(); }
        }, { rootMargin: '200px 0px' });
        vio.observe(section);
        return;
    }

    section.style.opacity = '0';
    section.style.transform = 'translateY(40px) scale(0.97)';
    section.style.transition = 'opacity 1s cubic-bezier(0.16, 1, 0.3, 1), transform 1s cubic-bezier(0.16, 1, 0.3, 1)';

    const io = new IntersectionObserver((entries) => {
        entries.forEach((e) => {
            if (!e.isIntersecting) return;
            section.style.opacity = '1';
            section.style.transform = 'none';
            seen = true;
            loadVideos();
            // Reinicia la animación de las cards del mockup para que se vean al llegar.
            section.querySelectorAll('.vp-pane.active .vp-stat').forEach((el) => {
                el.style.animation = 'none';
                void el.offsetWidth;
                el.style.animation = '';
            });
            io.disconnect();
        });
    }, { threshold: 0.1, rootMargin: '0px 0px -50px 0px' });

    io.observe(section);
})();