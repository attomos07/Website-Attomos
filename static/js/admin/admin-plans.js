/* ============================================================
   admin-plans.js — Planes por giro, Attomos Admin
   Precio dinámico, costos (Railway, bucket, Stripe, CFDI) y la
   tabla de cuánto se gana. calc() debe dar lo mismo que
   CalcWithRailway() en models/vertical_plan.go.
   ============================================================ */

const API = '/admin/api/vertical-plans';
const SCENARIOS_USD = [2, 5, 10, 20];

// Valores de un plan nuevo (mismos que el plan de ópticas inicial).
const NEW_PLAN = {
    id: 0, slug: '', giro: '', name: '', description: '', features: '', badge: '',
    previewImageUrl: '', active: false, sortOrder: 0,
    priceMode: 'auto', softwareMxn: 300, priceMxn: 0, roundTo9: true,
    railwayUsd: 5, bucketGb: 1, bucketUsdPerGb: 0.015, storagePriceUsdPerGb: 0.02, otherCostsMxn: 0, exchangeRate: 20,
    marginPct: 40, feeMxn: 40, stripePct: 3.6, stripeFixedMxn: 3, stripeIvaPct: 16,
};

// Campo del formulario → propiedad del plan.
const TEXT_FIELDS = {
    fGiro: 'giro', fSlug: 'slug', fName: 'name', fBadge: 'badge',
    fDescription: 'description', fFeatures: 'features', fPreview: 'previewImageUrl',
};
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
let deleteArmed = false;

const $ = (id) => document.getElementById(id);

// ── Formato ─────────────────────────────────────────────
const mxn = new Intl.NumberFormat('es-MX', { style: 'currency', currency: 'MXN', minimumFractionDigits: 2, maximumFractionDigits: 2 });
const mxn0 = new Intl.NumberFormat('es-MX', { style: 'currency', currency: 'MXN', minimumFractionDigits: 0, maximumFractionDigits: 0 });
const fmt = (n) => mxn.format(n || 0);
const fmtPrice = (n) => (Number.isInteger(Math.round((n || 0) * 100) / 100) ? mxn0 : mxn).format(n || 0);
const fmtNum = (n, d = 2) => (n || 0).toLocaleString('es-MX', { minimumFractionDigits: 0, maximumFractionDigits: d });
const fmtPct = (n) => `${(n || 0).toFixed(1)}%`;
const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

// ── Cálculo ─────────────────────────────────────────────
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

// ── Carga ───────────────────────────────────────────────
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
    $('editor').style.display = 'none';
    $('emptyState').style.display = '';
}

function select(plan) {
    current = { ...plan };
    deleteArmed = false;
    resetDeleteBtn();
    $('emptyState').style.display = 'none';
    $('editor').style.display = '';
    fillForm();
    renderTabs();
    render();
}

// ── Pestañas ────────────────────────────────────────────
function renderTabs() {
    const tabs = $('planTabs');
    const items = plans.map((p) => `
        <button type="button" class="plan-tab ${current && current.id === p.id ? 'active' : ''}" data-id="${p.id}">
            <span class="dot ${p.active ? '' : 'off'}"></span>${esc(p.giro || p.name)}
        </button>`);
    if (current && !current.id) {
        items.push(`<button type="button" class="plan-tab active" data-id="0"><span class="dot off"></span>${esc(current.giro || 'Nuevo plan')}</button>`);
    }
    tabs.innerHTML = items.join('');
    tabs.querySelectorAll('.plan-tab').forEach((btn) => {
        btn.addEventListener('click', () => {
            const id = Number(btn.dataset.id);
            if (!id) return;
            const p = plans.find((x) => x.id === id);
            if (p) select(p);
        });
    });
}

// ── Formulario ──────────────────────────────────────────
function fillForm() {
    for (const [id, key] of Object.entries(TEXT_FIELDS)) $(id).value = current[key] ?? '';
    for (const [id, key] of Object.entries(NUM_FIELDS)) $(id).value = current[key] ?? 0;
    for (const [id, key] of Object.entries(BOOL_FIELDS)) $(id).checked = !!current[key];
    $('deleteBtn').style.display = current.id ? '' : 'none';
}

function readForm() {
    for (const [id, key] of Object.entries(TEXT_FIELDS)) current[key] = $(id).value;
    for (const [id, key] of Object.entries(NUM_FIELDS)) {
        const v = parseFloat($(id).value);
        current[key] = Number.isFinite(v) ? v : 0;
    }
    current.sortOrder = Math.round(current.sortOrder);
    for (const [id, key] of Object.entries(BOOL_FIELDS)) current[key] = $(id).checked;
}

// ── Render de cálculos ──────────────────────────────────
function render() {
    const p = current;
    const c = calc(p);
    const manual = p.priceMode === 'manual';

    // Modo
    document.querySelectorAll('#modeSeg button').forEach((b) => b.classList.toggle('active', b.dataset.mode === p.priceMode));
    $('manualField').style.display = manual ? '' : 'none';
    $('roundField').style.display = manual ? 'none' : '';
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
    $('statNet').classList.toggle('neg', c.netMxn < 0);
    $('statPct').textContent = fmtPct(c.netPct);
    $('statPct').classList.toggle('neg', c.netPct < 0);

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
            <td>$${fmtNum(usd)} USD${isCurrent ? '<span class="pill">actual</span>' : ''}</td>
            <td class="num">${fmt(s.railwayMxn)}</td>
            <td class="num">${fmt(s.chargeMxn)}</td>
            <td class="num">${fmt(s.stripeMxn + s.bucketCostMxn + p.otherCostsMxn)}<span class="sub">Stripe, bucket y otros</span></td>
            <td class="num ${cls}">${fmt(s.netMxn)}</td>
            <td class="num ${cls}">${fmtPct(s.netPct)}</td>
        </tr>`;
    }).join('');
}

// ── Guardar / eliminar ──────────────────────────────────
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

function resetDeleteBtn() {
    const btn = $('deleteBtn');
    btn.classList.remove('confirm');
    btn.querySelector('span').textContent = 'Eliminar plan';
}

async function remove() {
    if (!current?.id) return;
    const btn = $('deleteBtn');
    // Primer clic arma, segundo clic elimina (sin diálogos del navegador).
    if (!deleteArmed) {
        deleteArmed = true;
        btn.classList.add('confirm');
        btn.querySelector('span').textContent = '¿Seguro? Clic otra vez';
        setTimeout(() => { deleteArmed = false; resetDeleteBtn(); }, 4000);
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
        deleteArmed = false;
        resetDeleteBtn();
    }
}

// ── Aviso ───────────────────────────────────────────────
let toastTimer;
function toast(msg, isError = false) {
    const t = $('toast');
    t.textContent = msg;
    t.classList.toggle('error', isError);
    t.classList.add('show');
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => t.classList.remove('show'), 2800);
}

// ── Eventos ─────────────────────────────────────────────
document.addEventListener('DOMContentLoaded', () => {
    const allIds = [...Object.keys(TEXT_FIELDS), ...Object.keys(NUM_FIELDS), ...Object.keys(BOOL_FIELDS)];
    allIds.forEach((id) => {
        $(id).addEventListener('input', () => {
            if (!current) return;
            readForm();
            render();
            if (id === 'fGiro' && !current.id) renderTabs();
        });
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
        $('emptyState').style.display = 'none';
        $('editor').style.display = '';
        fillForm();
        renderTabs();
        render();
        $('fGiro').focus();
    });

    $('saveBtn').addEventListener('click', save);
    $('deleteBtn').addEventListener('click', remove);

    loadPlans();
});