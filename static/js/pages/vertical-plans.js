/* ============================================================
   vertical-plans.js — Index → "Software para tu giro"
   Cambia de giro con el control segmentado y anima la sección
   al entrar en pantalla.
   ============================================================ */

(function () {
    const section = document.getElementById('planes-giro');
    if (!section) return;

    const tabs = section.querySelectorAll('.vp-tab');
    const panes = section.querySelectorAll('.vp-pane');

    function show(slug) {
        tabs.forEach((t) => {
            const on = t.dataset.slug === slug;
            t.classList.toggle('active', on);
            t.setAttribute('aria-selected', on ? 'true' : 'false');
        });
        panes.forEach((p) => p.classList.toggle('active', p.dataset.slug === slug));
    }

    tabs.forEach((t) => t.addEventListener('click', () => show(t.dataset.slug)));

    // Con un solo giro, la pestaña sola sobra.
    if (tabs.length < 2) {
        const bar = section.querySelector('.vp-tabs');
        if (bar) bar.style.display = 'none';
    }

    // Entrada suave, igual que las demás secciones del index.
    const reduce = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    if (reduce || !('IntersectionObserver' in window)) return;

    section.style.opacity = '0';
    section.style.transform = 'translateY(40px) scale(0.97)';
    section.style.transition = 'opacity 1s cubic-bezier(0.16, 1, 0.3, 1), transform 1s cubic-bezier(0.16, 1, 0.3, 1)';

    const io = new IntersectionObserver((entries) => {
        entries.forEach((e) => {
            if (!e.isIntersecting) return;
            section.style.opacity = '1';
            section.style.transform = 'none';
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