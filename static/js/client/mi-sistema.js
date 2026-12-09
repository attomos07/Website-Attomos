/* ============================================================
   mi-sistema.js — Mi sistema (white label, solo software)
   Muestra si el sistema del cliente ya está en línea, su liga,
   su plan, lo que lleva de consumo y lo que se le ha cobrado.
   El software va aparte del plan de agentes: el cliente puede
   comprar su agente él solo desde /plans.
   API: GET /api/mi-sistema (handlers/client_projects.go)
   ============================================================ */

(function () {
    const WA = '526623710899';
    const $ = (id) => document.getElementById(id);
    const mxn = new Intl.NumberFormat('es-MX', { style: 'currency', currency: 'MXN' });
    const mxn0 = { format: (n) => (Number.isInteger(n) ? new Intl.NumberFormat('es-MX', { style: 'currency', currency: 'MXN', maximumFractionDigits: 0 }) : mxn).format(n) };
    const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
    const fmtDate = (d, opts = { day: 'numeric', month: 'long' }) => (d ? new Date(d).toLocaleDateString('es-MX', opts) : '—');
    const wa = (text) => `https://wa.me/${WA}?text=${encodeURIComponent(text)}`;

    const ICON = {
        clock: '<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="10"/><polyline points="12 6 12 12 16 14"/></svg>',
        check: '<svg viewBox="0 0 24 24"><polyline points="20 6 9 17 4 12"/></svg>',
        globe: '<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="10"/><line x1="2" y1="12" x2="22" y2="12"/><path d="M12 2a15.3 15.3 0 0 1 4 10 15.3 15.3 0 0 1-4 10 15.3 15.3 0 0 1-4-10 15.3 15.3 0 0 1 4-10z"/></svg>',
        off: '<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="10"/><line x1="4.93" y1="4.93" x2="19.07" y2="19.07"/></svg>',
        ext: '<svg viewBox="0 0 24 24"><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/><polyline points="15 3 21 3 21 9"/><line x1="10" y1="14" x2="21" y2="3"/></svg>',
        copy: '<svg viewBox="0 0 24 24"><rect x="9" y="9" width="13" height="13" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/></svg>',
    };

    async function load() {
        let data;
        try {
            const res = await fetch('/api/mi-sistema', { credentials: 'include' });
            if (res.status === 401) { window.location.href = '/login'; return; }
            data = await res.json();
        } catch (_) {
            $('msHero').innerHTML = '<div class="ms-hero-body"><h2>No se pudo cargar tu sistema</h2><p>Revisa tu conexión y vuelve a intentarlo.</p></div>';
            return;
        }
        // Sin sistema (nunca lo compró): su panel es el de siempre.
        if (!data.project) { window.location.href = '/dashboard'; return; }
        render(data);
    }

    function render(data) {
        const p = data.project || {};
        const company = data.company || 'tu negocio';
        if (data.company) $('msSubtitle').textContent = `El sistema de ${data.company} en línea, tu plan y lo que llevas de consumo este mes.`;

        renderHero(p, company);
        renderAlert(data);

        // Indicadores
        $('msStats').hidden = false;
        // Valores cortos: la tarjeta es angosta; el detalle va en la etiqueta.
        $('statPlanName').textContent = `${p.planName || 'Tu plan'} · al mes`;
        $('statPlan').textContent = mxn0.format(p.planPriceMxn || 0);
        $('statNext').textContent = fmtDate(data.subscription?.nextChargeAt, { day: 'numeric', month: 'short' });
        if (p.status === 'active') {
            $('statHosting').textContent = p.estimatedExcessMxn > 0 ? `+${mxn.format(p.estimatedExcessMxn)}` : 'Incluido';
            $('statStorage').textContent = `${(p.lastBucketGb || 0).toFixed(2)} GB`;
            $('statStorageLbl').textContent = `Almacenamiento · ${mxn.format(p.estimatedStorageMxn || 0)}`;
        } else {
            $('statHosting').textContent = '—';
            $('statStorage').textContent = '—';
        }

        // Cómo se cobra
        const rows = [
            ['Plan', `${mxn.format(p.planPriceMxn || 0)} fijo cada mes`, 'Incluye tu sistema, el hosting y el mantenimiento.'],
            ['Hosting', 'Incluido', 'Solo si tu sistema usa más servidor de lo normal en un mes, ese mes se suma la diferencia.'],
            ['Almacenamiento', `${mxn.format(p.storagePriceMxnPerGb || 0)} por GB al mes`, 'Las fotos y archivos que guardas. Pagas solo lo que usas.'],
        ];
        $('msBilling').innerHTML = rows.map(([k, v, d]) => `<li><div><strong>${esc(k)}</strong><span>${esc(d)}</span></div><b>${esc(v)}</b></li>`).join('');
        if (p.status === 'active' && (p.estimatedExtrasMxn || 0) > 0) {
            $('msBilling').innerHTML += `<li class="ms-estimate"><div><strong>Este mes, hasta hoy</strong><span>Se suma a tu próximo cobro del ${esc(fmtDate(data.subscription?.nextChargeAt))}.</span></div><b>+${esc(mxn.format(p.estimatedExtrasMxn))}</b></li>`;
        }

        const charges = data.charges || [];
        $('msChargesWrap').hidden = charges.length === 0;
        $('msCharges').innerHTML = charges.map((c) => `<tr>
            <td>${esc(fmtDate(c.periodEnd, { month: 'long', year: 'numeric' }))}</td>
            <td class="num">${mxn.format(c.excessMxn)}</td>
            <td class="num">${mxn.format(c.storageMxn)}<span class="sub">${(c.bucketGb || 0).toFixed(2)} GB</span></td>
            <td class="num"><b>${mxn.format(c.totalMxn)}</b></td>
        </tr>`).join('');

        renderAgent(data.agentPlan);
        $('msSupportBtn').href = wa(`Hola, soy de ${company}. Tengo una duda con mi sistema.`);
        $('msGrid').hidden = false;
    }

    function renderHero(p, company) {
        const hero = $('msHero');
        hero.className = `admin-panel ms-hero is-${p.status || 'pending'}`;

        if (p.status === 'active' && p.siteUrl) {
            const shown = p.customDomain || p.railwayDomain;
            const temp = !p.customDomain;
            hero.innerHTML = `
                <span class="ms-hero-ic">${ICON.globe}</span>
                <div class="ms-hero-body">
                    <span class="ms-pill ok">En línea</span>
                    <h2>Tu sistema está listo</h2>
                    <a class="ms-domain" href="${esc(p.siteUrl)}" target="_blank" rel="noopener">${esc(shown)}</a>
                    <div class="ms-hero-actions">
                        <a class="btn solid" href="${esc(p.siteUrl)}" target="_blank" rel="noopener">${ICON.ext} Abrir mi sistema</a>
                        <button type="button" class="btn" id="msCopy">${ICON.copy} Copiar liga</button>
                    </div>
                    ${temp ? `<p class="ms-note">Esta es una dirección temporal. ¿Quieres usar tu propio dominio, como <b>tunegocio.com</b>? <a href="${esc(wa(`Hola, soy de ${company}. Quiero conectar mi propio dominio a mi sistema.`))}" target="_blank" rel="noopener">Escríbenos</a> y lo conectamos.</p>` : ''}
                </div>`;
            $('msCopy').addEventListener('click', async () => {
                try { await navigator.clipboard.writeText(p.siteUrl); toast('Liga copiada'); } catch (_) { toast(p.siteUrl); }
            });
            return;
        }

        if (p.status === 'cancelled') {
            hero.innerHTML = `
                <span class="ms-hero-ic">${ICON.off}</span>
                <div class="ms-hero-body">
                    <span class="ms-pill off">Cancelado</span>
                    <h2>Tu suscripción está cancelada</h2>
                    <p>Puedes volver a activar tu sistema cuando quieras. Lo dejamos como estaba.</p>
                    <div class="ms-hero-actions"><a class="btn solid" href="${esc(checkoutUrl(p.planId))}">Reactivar mi sistema</a></div>
                </div>`;
            return;
        }

        // Pagó y estamos instalando su sistema.
        hero.innerHTML = `
            <span class="ms-hero-ic">${ICON.clock}</span>
            <div class="ms-hero-body">
                <span class="ms-pill wait">En preparación</span>
                <h2>Estamos preparando tu sistema</h2>
                <p>Ya recibimos tu pago. En cuanto tu sistema esté listo, aquí te aparece la liga para entrar.</p>
                <ol class="ms-steps">
                    <li class="done"><span>${ICON.check}</span>Pago recibido</li>
                    <li class="now"><span></span>Instalando tu sistema</li>
                    <li><span></span>Listo para usar</li>
                </ol>
            </div>`;
    }

    const checkoutUrl = (planId) => `/checkout?plan=${encodeURIComponent(planId || '')}&billing=monthly`;
    const AGENT_NAMES = { gratuito: 'Gratuito', proton: 'Protón', neutron: 'Neutrón', electron: 'Electrón' };

    // Agente de WhatsApp: lo compra él solo en /plans (es otra suscripción;
    // su sistema no se toca). Si ya lo tiene, lo manda a sus agentes.
    function renderAgent(agentPlan) {
        const box = document.querySelector('.ms-agent');
        const btn = $('msAgentBtn');
        btn.removeAttribute('target');
        btn.removeAttribute('rel');
        if (agentPlan) {
            box.classList.add('has-agent');
            box.querySelector('h2').textContent = 'Tu agente de WhatsApp';
            box.querySelector('p').textContent = `Tienes el plan ${AGENT_NAMES[agentPlan] || agentPlan}. Configura tu agente, revisa sus conversaciones y conéctalo con tu sistema.`;
            btn.textContent = 'Ir a mis agentes';
            btn.href = '/my-agents';
            return;
        }
        btn.textContent = 'Ver planes del agente';
        btn.href = '/plans';
        const note = document.createElement('span');
        note.className = 'ms-agent-note';
        note.textContent = 'Se cobra aparte de tu sistema. Tu sistema sigue igual.';
        btn.insertAdjacentElement('afterend', note);
    }

    // Pago atrasado o cancelación programada
    function renderAlert(data) {
        const sub = data.subscription || {};
        const el = $('msAlert');
        if (!el) return;
        let html = '';
        if (sub.status === 'past_due') {
            html = '<strong>No pudimos cobrar tu plan.</strong> Actualiza tu tarjeta en <a href="/billing/payment-method">Método de pago</a> para que tu sistema siga en línea.';
        } else if (sub.cancelAtPeriodEnd && sub.nextChargeAt) {
            html = `<strong>Tu plan termina el ${esc(fmtDate(sub.nextChargeAt))}.</strong> Después de esa fecha tu sistema se apaga.`;
        }
        el.innerHTML = html;
        el.hidden = !html;
    }

    let toastTimer;
    function toast(msg) {
        const t = $('msToast');
        t.textContent = msg;
        t.classList.add('show');
        clearTimeout(toastTimer);
        toastTimer = setTimeout(() => t.classList.remove('show'), 2400);
    }

    document.addEventListener('DOMContentLoaded', load);
})();