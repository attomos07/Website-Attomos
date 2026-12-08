/* ============================================================
   admin-plans.js — Planes por giro, Attomos Admin
   Precio dinámico, costos (Railway, bucket, Stripe), video de
   YouTube, descripción con editor de texto y características con
   su detalle. calc() debe dar lo mismo que CalcWithRailway() en
   models/vertical_plan.go.
   ============================================================ */

(function () {
    const API = '/admin/api/vertical-plans';
    const SCENARIOS_USD = [2, 5, 10, 20];

    // Valores de un plan nuevo (mismos que el plan de ópticas inicial).
    const NEW_PLAN = {
        id: 0, slug: '', giro: '', name: '', description: '', features: '', badge: '',
        previewVideoUrl: '', active: false, sortOrder: 0,
        priceMode: 'auto', softwareMxn: 300, priceMxn: 0, roundTo9: true,
        railwayUsd: 5, bucketGb: 1, bucketUsdPerGb: 0.015, storagePriceUsdPerGb: 0.02, otherCostsMxn: 0, exchangeRate: 20,
        marginPct: 40, feeMxn: 40, stripePct: 3.6, stripeFixedMxn: 3, stripeIvaPct: 16,
    };

    // Campo del formulario → propiedad del plan.
    const TEXT_FIELDS = { fGiro: 'giro', fSlug: 'slug', fName: 'name', fBadge: 'badge', fVideo: 'previewVideoUrl' };
    const NUM_FIELDS = {
        fSort: 'sortOrder', fSoftware: 'softwareMxn', fPrice: 'priceMxn',
        fRailway: 'railwayUsd', fRate: 'exchangeRate', fBucketGB: 'bucketGb', fBucketPrice: 'bucketUsdPerGb',
        fStoragePrice: 'storagePriceUsdPerGb',
        fOther: 'otherCostsMxn', fMargin: 'marginPct', fFee: 'feeMxn',
        fStripePct: 'stripePct', fStripeFixed: 'stripeFixedMxn', fIva: 'stripeIvaPct',
    };
    const BOOL_FIELDS = { fActive: 'active', fRound: 'roundTo9' };

    let plans = [];      // planes guardados
    let current = null;  // copia en edición
    let features = [];   // [{ title, details: [] }] del plan en edición
    let deleteArmed = false;

    const $ = (id) => document.getElementById(id);

    // ── Formato ─────────────────────────────────────────
    const mxn = new Intl.NumberFormat('es-MX', { style: 'currency', currency: 'MXN', minimumFractionDigits: 2, maximumFractionDigits: 2 });
    const mxn0 = new Intl.NumberFormat('es-MX', { style: 'currency', currency: 'MXN', minimumFractionDigits: 0, maximumFractionDigits: 0 });
    const fmt = (n) => mxn.format(n || 0);
    const fmtPrice = (n) => (Number.isInteger(Math.round((n || 0) * 100) / 100) ? mxn0 : mxn).format(n || 0);
    const fmtNum = (n, d = 2) => (n || 0).toLocaleString('es-MX', { minimumFractionDigits: 0, maximumFractionDigits: d });
    const fmtPct = (n) => `${(n || 0).toFixed(1)}%`;
    const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

    // ── Cálculo ─────────────────────────────────────────
    function roundUpTo9(x) {
        if (x <= 0) return 0;
        const n = Math.ceil(x);
        let r = Math.floor(n / 10) * 10 + 9;
        if (r < n) r += 10;
        return r;
    }

    function calc(p, railwayUsd = p.railwayUsd) {
        const tc = p.exchangeRate || 0;
        const c = {};
        c.railwayMxn = railwayUsd * tc;
        c.railwayMarginMxn = c.railwayMxn * p.marginPct / 100;
        c.hostingMxn = c.railwayMxn + c.railwayMarginMxn + p.feeMxn;
        c.rawAutoMxn = p.softwareMxn + c.hostingMxn;
        c.autoPriceMxn = p.roundTo9 ? roundUpTo9(c.rawAutoMxn) : c.rawAutoMxn;
        c.priceMxn = p.priceMode === 'manual' ? p.priceMxn : c.autoPriceMxn;
        c.storageChargeMxn = p.bucketGb * p.storagePriceUsdPerGb * tc;
        c.bucketCostMxn = p.bucketGb * p.bucketUsdPerGb * tc;
        c.chargeMxn = c.priceMxn + c.storageChargeMxn;
        c.stripeMxn = c.chargeMxn > 0 ? (c.chargeMxn * p.stripePct / 100 + p.stripeFixedMxn) * (1 + p.stripeIvaPct / 100) : 0;
        c.totalCostMxn = c.railwayMxn + c.bucketCostMxn + c.stripeMxn + p.otherCostsMxn;
        c.netMxn = c.chargeMxn - c.totalCostMxn;
        c.netPct = c.chargeMxn > 0 ? c.netMxn / c.chargeMxn * 100 : 0;
        return c;
    }

    // ── YouTube ─────────────────────────────────────────
    // Debe aceptar lo mismo que YouTubeID() en models/vertical_plan.go.
    function youtubeId(link) {
        link = (link || '').trim();
        if (!link) return '';
        if (!link.includes('://')) link = 'https://' + link;
        let u;
        try { u = new URL(link); } catch (_) { return ''; }
        const host = u.hostname.toLowerCase().replace(/^www\./, '').replace(/^m\./, '');
        let id = '';
        if (host === 'youtu.be') {
            id = u.pathname.replace(/^\/+|\/+$/g, '');
        } else if (['youtube.com', 'youtube-nocookie.com', 'music.youtube.com'].includes(host)) {
            id = u.searchParams.get('v') || '';
            if (!id) {
                const parts = u.pathname.replace(/^\/+|\/+$/g, '').split('/');
                if (parts.length === 2 && ['embed', 'shorts', 'live', 'v'].includes(parts[0])) id = parts[1];
            }
        }
        return /^[A-Za-z0-9_-]{11}$/.test(id) ? id : '';
    }

    function renderVideo() {
        const link = $('fVideo').value.trim();
        const id = youtubeId(link);
        const hint = $('videoHint');
        $('videoPreview').hidden = !id;
        if (id) $('videoThumb').src = `https://i.ytimg.com/vi/${id}/mqdefault.jpg`;
        if (link && !id) {
            hint.textContent = 'Esa liga no es de YouTube o no se reconoce. Copia la liga del video (youtube.com/watch?v=… o youtu.be/…).';
            hint.style.color = '#dc2626';
        } else {
            hint.textContent = 'Se ve en la pantalla de la PC del index. Si lo dejas vacío se muestra el mockup del giro.';
            hint.style.color = '';
        }
    }

    // ── Características: texto ↔ lista ──────────────────
    // Formato guardado: un título por línea; las líneas con "-" son su detalle.
    function parseFeatures(text) {
        const out = [];
        (text || '').split('\n').forEach((line) => {
            const s = line.trim();
            if (!s) return;
            if (/^[-•]/.test(s)) {
                const d = s.replace(/^[-•]+/, '').trim();
                if (d && out.length) out[out.length - 1].details.push(d);
                return;
            }
            out.push({ title: s, details: [] });
        });
        return out;
    }

    function serializeFeatures() {
        const lines = [];
        features.forEach((f) => {
            const title = f.title.trim();
            if (!title) return;
            lines.push(title);
            f.details.forEach((d) => { if (d.trim()) lines.push('- ' + d.trim()); });
        });
        return lines.join('\n');
    }

    const ICONS = {
        up: '<svg viewBox="0 0 24 24"><polyline points="18 15 12 9 6 15"/></svg>',
        down: '<svg viewBox="0 0 24 24"><polyline points="6 9 12 15 18 9"/></svg>',
        trash: '<svg viewBox="0 0 24 24"><polyline points="3 6 5 6 21 6"/><path d="M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6"/><path d="M10 11v6M14 11v6"/><path d="M9 6V4a1 1 0 0 1 1-1h4a1 1 0 0 1 1 1v2"/></svg>',
        x: '<svg viewBox="0 0 24 24"><line x1="18" y1="6" x2="6" y2="18"/><line x1="6" y1="6" x2="18" y2="18"/></svg>',
    };

    function renderFeatures(focus) {
        const box = $('featuresEditor');
        box.innerHTML = features.map((f, i) => `
            <div class="vpa-feature" data-i="${i}">
                <div class="vpa-feature-head">
                    <span class="vpa-feature-num">${i + 1}</span>
                    <input type="text" class="vpa-f-title" value="${esc(f.title)}" placeholder="Ej. Recepción con punto de venta" maxlength="120" aria-label="Característica ${i + 1}">
                    <button type="button" class="vpa-icon-btn" data-act="up" title="Subir" ${i === 0 ? 'disabled' : ''}>${ICONS.up}</button>
                    <button type="button" class="vpa-icon-btn" data-act="down" title="Bajar" ${i === features.length - 1 ? 'disabled' : ''}>${ICONS.down}</button>
                    <button type="button" class="vpa-icon-btn is-danger" data-act="del" title="Quitar característica">${ICONS.trash}</button>
                </div>
                <div class="vpa-feature-details">
                    ${f.details.map((d, j) => `
                        <div class="vpa-detail" data-j="${j}">
                            <input type="text" class="vpa-f-detail" value="${esc(d)}" placeholder="Qué incluye" maxlength="200" aria-label="Detalle ${j + 1}">
                            <button type="button" class="vpa-icon-btn is-danger" data-act="del-detail" title="Quitar detalle">${ICONS.x}</button>
                        </div>`).join('')}
                    <button type="button" class="vpa-add-detail" data-act="add-detail">+ Agregar detalle</button>
                </div>
            </div>`).join('');
        if (focus) {
            const el = box.querySelector(focus);
            if (el) el.focus();
        }
    }

    function initFeaturesEditor() {
        const box = $('featuresEditor');
        box.addEventListener('input', (e) => {
            const card = e.target.closest('.vpa-feature');
            if (!card) return;
            const i = Number(card.dataset.i);
            if (e.target.classList.contains('vpa-f-title')) features[i].title = e.target.value;
            if (e.target.classList.contains('vpa-f-detail')) {
                const j = Number(e.target.closest('.vpa-detail').dataset.j);
                features[i].details[j] = e.target.value;
            }
        });
        // Enter en un detalle agrega otro debajo
        box.addEventListener('keydown', (e) => {
            if (e.key !== 'Enter') return;
            const card = e.target.closest('.vpa-feature');
            if (!card) return;
            e.preventDefault();
            const i = Number(card.dataset.i);
            const row = e.target.closest('.vpa-detail');
            const j = row ? Number(row.dataset.j) + 1 : 0;
            features[i].details.splice(j, 0, '');
            renderFeatures(`.vpa-feature[data-i="${i}"] .vpa-detail[data-j="${j}"] input`);
        });
        box.addEventListener('click', (e) => {
            const btn = e.target.closest('[data-act]');
            if (!btn) return;
            const card = btn.closest('.vpa-feature');
            const i = Number(card.dataset.i);
            const act = btn.dataset.act;
            if (act === 'up' && i > 0) [features[i - 1], features[i]] = [features[i], features[i - 1]];
            if (act === 'down' && i < features.length - 1) [features[i + 1], features[i]] = [features[i], features[i + 1]];
            if (act === 'del') features.splice(i, 1);
            if (act === 'add-detail') {
                features[i].details.push('');
                renderFeatures(`.vpa-feature[data-i="${i}"] .vpa-detail:last-of-type input`);
                return;
            }
            if (act === 'del-detail') features[i].details.splice(Number(btn.closest('.vpa-detail').dataset.j), 1);
            renderFeatures();
        });
        $('addFeatureBtn').addEventListener('click', () => {
            features.push({ title: '', details: [''] });
            renderFeatures(`.vpa-feature[data-i="${features.length - 1}"] .vpa-f-title`);
        });
    }

    // ── Editor de texto (descripción) ───────────────────
    function initDescriptionEditor() {
        const surface = $('fDescription');
        const bar = document.querySelector('#descEditor .vpa-editor-bar');

        bar.addEventListener('mousedown', (e) => { if (e.target.closest('button')) e.preventDefault(); }); // no perder la selección
        bar.addEventListener('click', (e) => {
            const btn = e.target.closest('button[data-cmd]');
            if (!btn) return;
            surface.focus();
            const cmd = btn.dataset.cmd;
            if (cmd === 'createLink') {
                const url = window.prompt('Liga (https://…)', 'https://');
                if (!url || !/^(https?:|mailto:)/i.test(url.trim())) return;
                document.execCommand('createLink', false, url.trim());
            } else if (cmd === 'removeFormat') {
                document.execCommand('removeFormat', false, null);
                document.execCommand('unlink', false, null);
            } else {
                document.execCommand(cmd, false, null);
            }
            updateBarState();
        });

        // Pegar como texto plano (sin estilos de Word o de otras páginas)
        surface.addEventListener('paste', (e) => {
            e.preventDefault();
            const text = (e.clipboardData || window.clipboardData).getData('text/plain');
            document.execCommand('insertText', false, text);
        });

        function updateBarState() {
            ['bold', 'italic', 'underline', 'insertUnorderedList', 'insertOrderedList'].forEach((cmd) => {
                const b = bar.querySelector(`[data-cmd="${cmd}"]`);
                let on = false;
                try { on = document.queryCommandState(cmd); } catch (_) {}
                if (b) b.classList.toggle('is-active', on && surface.contains(document.getSelection()?.anchorNode));
            });
        }
        document.addEventListener('selectionchange', updateBarState);
        try { document.execCommand('defaultParagraphSeparator', false, 'p'); } catch (_) {}
    }

    // El editor deja <div>, &nbsp; o un <br> suelto: se limpia antes de guardar.
    function descriptionHTML() {
        const html = $('fDescription').innerHTML.trim();
        const text = $('fDescription').textContent.trim();
        return text ? html : '';
    }

    function setDescription(value) {
        const v = value || '';
        // Planes de antes del editor: texto plano
        $('fDescription').innerHTML = v.includes('<') ? v : (v ? `<p>${esc(v)}</p>` : '');
    }

    // ── Carga ───────────────────────────────────────────
    async function loadPlans(selectId) {
        try {
            const res = await fetch(API, { credentials: 'include' });
            if (res.status === 401 || res.status === 403) { window.location.href = '/admin/login'; return; }
            const data = await res.json();
            plans = (data.plans || []).map((row) => row.plan);
        } catch (e) {
            toast('No se pudieron cargar los planes', true);
            plans = [];
        }
        const pick = plans.find((p) => p.id === selectId) || plans[0];
        if (pick) select(pick); else showEmpty();
    }

    function showEmpty() {
        current = null;
        renderTabs();
        $('editor').hidden = true;
        $('emptyState').hidden = false;
    }

    function select(plan) {
        current = { ...plan };
        disarmDelete();
        $('emptyState').hidden = true;
        $('editor').hidden = false;
        fillForm();
        renderTabs();
        render();
    }

    // ── Pestañas ────────────────────────────────────────
    function renderTabs() {
        const tabs = $('planTabs');
        const items = plans.map((p) => `
            <button type="button" role="tab" class="${current && current.id === p.id ? 'is-on' : ''}" data-id="${p.id}">
                <span class="dot ${p.active ? '' : 'off'}"></span>${esc(p.giro || p.name)}
            </button>`);
        if (current && !current.id) {
            items.push(`<button type="button" role="tab" class="is-on" data-id="0"><span class="dot off"></span>${esc(current.giro || 'Nuevo plan')}</button>`);
        }
        tabs.innerHTML = items.join('');
        tabs.hidden = items.length === 0;
    }

    // ── Formulario ──────────────────────────────────────
    function fillForm() {
        for (const [id, key] of Object.entries(TEXT_FIELDS)) $(id).value = current[key] ?? '';
        for (const [id, key] of Object.entries(NUM_FIELDS)) $(id).value = current[key] ?? 0;
        for (const [id, key] of Object.entries(BOOL_FIELDS)) $(id).checked = !!current[key];
        setDescription(current.description);
        features = parseFeatures(current.features);
        renderFeatures();
        renderVideo();
        $('deleteBtn').hidden = !current.id;
    }

    function readForm() {
        for (const [id, key] of Object.entries(TEXT_FIELDS)) current[key] = $(id).value;
        for (const [id, key] of Object.entries(NUM_FIELDS)) {
            const v = parseFloat($(id).value);
            current[key] = Number.isFinite(v) ? v : 0;
        }
        current.sortOrder = Math.round(current.sortOrder);
        for (const [id, key] of Object.entries(BOOL_FIELDS)) current[key] = $(id).checked;
        current.description = descriptionHTML();
        current.features = serializeFeatures();
    }

    // ── Render de cálculos ──────────────────────────────
    function render() {
        const p = current;
        const c = calc(p);
        const manual = p.priceMode === 'manual';

        document.querySelectorAll('#modeSeg button').forEach((b) => b.classList.toggle('is-on', b.dataset.mode === p.priceMode));
        $('manualField').hidden = !manual;
        $('roundField').hidden = manual;
        $('priceResult').textContent = fmtPrice(c.priceMxn);
        $('priceResultLbl').innerHTML = manual
            ? `Precio en el index<small>sugerido automático: ${esc(fmtPrice(c.autoPriceMxn))}</small>`
            : 'Precio en el index<small>software + Railway con margen y fee</small>';

        // Almacenamiento: lo que cobras por GB y lo que ganas
        const tc = p.exchangeRate || 0;
        const perGbMxn = p.storagePriceUsdPerGb * tc;
        const perGbGain = (p.storagePriceUsdPerGb - p.bucketUsdPerGb) * tc;
        $('storageHint').textContent = `Se cobra aparte, por GB usado: $${perGbMxn.toFixed(2)} MXN por GB (ganas $${perGbGain.toFixed(2)} por GB).`;

        // Indicadores
        $('statPrice').textContent = fmt(c.chargeMxn);
        $('statCost').textContent = fmt(c.totalCostMxn);
        $('statNet').textContent = fmt(c.netMxn);
        $('statNet').classList.toggle('is-neg', c.netMxn < 0);
        $('statPct').textContent = fmtPct(c.netPct);
        $('statPct').classList.toggle('is-neg', c.netPct < 0);

        // Desglose
        const rows = [];
        const row = (label, sub, value, cls = '') =>
            rows.push(`<tr class="${cls}"><td>${esc(label)}${sub ? `<span class="sub">${esc(sub)}</span>` : ''}</td><td class="num">${value}</td></tr>`);

        if (manual) {
            row('Precio manual', 'precio del plan en el index', fmt(c.priceMxn));
        } else {
            row('Software Attomos', 'tu suscripción', fmt(p.softwareMxn));
            row('Railway', `$${fmtNum(p.railwayUsd)} USD × $${fmtNum(p.exchangeRate)}`, fmt(c.railwayMxn));
            row(`Margen ${fmtNum(p.marginPct, 1)}%`, 'sobre Railway', fmt(c.railwayMarginMxn));
            row('Fee fijo', 'cubre Stripe y tu tiempo', fmt(p.feeMxn));
            if (p.roundTo9 && c.autoPriceMxn !== c.rawAutoMxn) row('Redondeo a 9', '', `+${fmt(c.autoPriceMxn - c.rawAutoMxn)}`);
            row('Precio del plan', 'el que se ve en el index', fmt(c.priceMxn), 'total');
        }
        row('Almacenamiento', `${fmtNum(p.bucketGb, 2)} GB × $${fmtNum(p.storagePriceUsdPerGb, 3)} USD × $${fmtNum(p.exchangeRate)}`, `+${fmt(c.storageChargeMxn)}`);
        row('Cliente paga', 'un solo cargo en Stripe', fmt(c.chargeMxn), 'total charge');
        row('Comisión de Stripe', `${fmtNum(p.stripePct)}% + $${fmtNum(p.stripeFixedMxn)} + IVA ${fmtNum(p.stripeIvaPct, 1)}%`, `−${fmt(c.stripeMxn)}`, 'minus');
        row('Pagas a Railway (hosting)', 'en USD con tu tarjeta', `−${fmt(c.railwayMxn)}`, 'minus');
        row('Pagas a Railway (bucket)', `${fmtNum(p.bucketGb, 2)} GB × $${fmtNum(p.bucketUsdPerGb, 3)} USD`, `−${fmt(c.bucketCostMxn)}`, 'minus');
        if (p.otherCostsMxn > 0) row('Otros costos', '', `−${fmt(p.otherCostsMxn)}`, 'minus');
        row('Te queda', `${fmtPct(c.netPct)} del cobro`, fmt(c.netMxn), `total net ${c.netMxn < 0 ? 'neg' : ''}`);
        $('breakdownBody').innerHTML = rows.join('');

        // Escenarios
        const list = [...new Set([...SCENARIOS_USD, p.railwayUsd])].sort((a, b) => a - b);
        $('scenariosBody').innerHTML = list.map((usd) => {
            const s = calc(p, usd);
            const isCurrent = usd === p.railwayUsd;
            const cls = s.netMxn < 0 ? 'neg' : 'pos';
            return `<tr class="${isCurrent ? 'current' : ''}">
                <td>$${fmtNum(usd)} USD${isCurrent ? '<span class="vpa-pill">actual</span>' : ''}</td>
                <td class="num">${fmt(s.railwayMxn)}</td>
                <td class="num">${fmt(s.chargeMxn)}</td>
                <td class="num">${fmt(s.stripeMxn + s.bucketCostMxn + p.otherCostsMxn)}<span class="sub">Stripe, bucket y otros</span></td>
                <td class="num ${cls}">${fmt(s.netMxn)}</td>
                <td class="num ${cls}">${fmtPct(s.netPct)}</td>
            </tr>`;
        }).join('');
    }

    // ── Guardar / eliminar ──────────────────────────────
    async function save() {
        readForm();
        const btn = $('saveBtn');
        btn.disabled = true;
        try {
            const url = current.id ? `${API}/${current.id}` : API;
            const res = await fetch(url, {
                method: current.id ? 'PUT' : 'POST',
                credentials: 'include',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify(current),
            });
            const data = await res.json().catch(() => ({}));
            if (!res.ok) throw new Error(data.error || 'No se pudo guardar');
            toast('Plan guardado');
            await loadPlans(data.plan?.plan?.id);
        } catch (e) {
            toast(e.message, true);
        } finally {
            btn.disabled = false;
        }
    }

    let armTimer;
    function disarmDelete() {
        deleteArmed = false;
        clearTimeout(armTimer);
        const btn = $('deleteBtn');
        btn.classList.remove('is-armed');
        btn.querySelector('span').textContent = 'Eliminar plan';
    }

    async function remove() {
        if (!current?.id) return;
        const btn = $('deleteBtn');
        // Primer clic arma, segundo clic elimina (sin diálogos del navegador).
        if (!deleteArmed) {
            deleteArmed = true;
            btn.classList.add('is-armed');
            btn.querySelector('span').textContent = '¿Seguro? Clic otra vez';
            armTimer = setTimeout(disarmDelete, 4000);
            return;
        }
        btn.disabled = true;
        try {
            const res = await fetch(`${API}/${current.id}`, { method: 'DELETE', credentials: 'include' });
            const data = await res.json().catch(() => ({}));
            if (!res.ok) throw new Error(data.error || 'No se pudo eliminar');
            toast('Plan eliminado');
            await loadPlans();
        } catch (e) {
            toast(e.message, true);
        } finally {
            btn.disabled = false;
            disarmDelete();
        }
    }

    // ── Aviso ───────────────────────────────────────────
    let toastTimer;
    function toast(msg, isError = false) {
        const t = $('toast');
        t.textContent = msg;
        t.classList.toggle('error', isError);
        t.classList.add('show');
        clearTimeout(toastTimer);
        toastTimer = setTimeout(() => t.classList.remove('show'), 2800);
    }

    // ── Eventos ─────────────────────────────────────────
    document.addEventListener('DOMContentLoaded', () => {
        const allIds = [...Object.keys(TEXT_FIELDS), ...Object.keys(NUM_FIELDS), ...Object.keys(BOOL_FIELDS)];
        allIds.forEach((id) => {
            $(id).addEventListener('input', () => {
                if (!current) return;
                readForm();
                render();
                if (id === 'fGiro' && !current.id) renderTabs();
                if (id === 'fVideo') renderVideo();
            });
        });

        // Sin flechas: la rueda del mouse tampoco cambia los números
        document.querySelectorAll('#vpaPage input[type="number"]').forEach((input) => {
            input.addEventListener('wheel', () => { if (document.activeElement === input) input.blur(); }, { passive: true });
        });

        $('planTabs').addEventListener('click', (e) => {
            const btn = e.target.closest('button[data-id]');
            const id = Number(btn?.dataset.id);
            if (!id) return;
            const p = plans.find((x) => x.id === id);
            if (p) select(p);
        });

        document.querySelectorAll('#modeSeg button').forEach((b) => {
            b.addEventListener('click', () => {
                if (!current) return;
                readForm();
                current.priceMode = b.dataset.mode;
                // Al pasar a manual, arranca con el precio automático actual.
                if (current.priceMode === 'manual' && !current.priceMxn) {
                    current.priceMxn = calc({ ...current, priceMode: 'auto' }).autoPriceMxn;
                    $('fPrice').value = current.priceMxn;
                }
                render();
            });
        });

        $('newPlanBtn').addEventListener('click', () => {
            current = { ...NEW_PLAN, sortOrder: plans.length };
            disarmDelete();
            $('emptyState').hidden = true;
            $('editor').hidden = false;
            fillForm();
            if (!features.length) { features = [{ title: '', details: [''] }]; renderFeatures(); }
            renderTabs();
            render();
            $('fGiro').focus();
        });

        $('saveBtn').addEventListener('click', save);
        $('deleteBtn').addEventListener('click', remove);

        initFeaturesEditor();
        initDescriptionEditor();
        loadPlans();
    });
})();