/* ============================================================
   admin-projects.js — Admin → Proyectos (white label)
   Lista los clientes que pagan solo el software, vincula su
   proyecto de Railway y muestra su consumo y sus cobros.
   API: handlers/client_projects.go
   ============================================================ */

(function () {
    const API = '/admin/api/client-projects';
    const STATUS = { pending: 'Por instalar', active: 'Activo', cancelled: 'Cancelado' };

    let projects = [];
    let filter = '';
    let current = null; // proyecto abierto en el modal

    const $ = (id) => document.getElementById(id);
    const mxn = new Intl.NumberFormat('es-MX', { style: 'currency', currency: 'MXN' });
    const usd = (n) => `$${(n || 0).toFixed(2)} USD`;
    const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
    const fmtDate = (d) => (d ? new Date(d).toLocaleDateString('es-MX', { day: 'numeric', month: 'short', year: 'numeric' }) : '');
    const ago = (d) => {
        if (!d) return 'sin leer';
        const min = Math.round((Date.now() - new Date(d)) / 60000);
        if (min < 1) return 'hace un momento';
        if (min < 60) return `hace ${min} min`;
        const h = Math.round(min / 60);
        return h < 48 ? `hace ${h} h` : `el ${fmtDate(d)}`;
    };

    // ── Carga ───────────────────────────────────────────
    async function load() {
        try {
            const res = await fetch(API, { credentials: 'include' });
            if (res.status === 401 || res.status === 403) { window.location.href = '/admin/login'; return; }
            const data = await res.json();
            projects = data.projects || [];
            $('tokenAlert').hidden = !!data.railwayConnected;
        } catch (_) {
            toast('No se pudieron cargar los proyectos', true);
            projects = [];
        }
        render();
    }

    // ── Tabla ───────────────────────────────────────────
    function render() {
        const active = projects.filter((p) => p.status === 'active');
        $('statPending').textContent = projects.filter((p) => p.status === 'pending').length;
        $('statActive').textContent = active.length;
        $('statRailway').textContent = usd(active.reduce((s, p) => s + (p.lastRailwayUsd || 0), 0));
        $('statExtra').textContent = mxn.format(active.reduce((s, p) => s + (p.estimatedExtrasMxn || 0), 0));

        const list = filter ? projects.filter((p) => p.status === filter) : projects;
        $('emptyState').hidden = list.length > 0;
        $('emptyText').textContent = projects.length
            ? 'No hay proyectos con ese estado.'
            : 'Todavía no hay clientes del white label. Aparecen aquí solos cuando pagan un plan por giro.';

        $('projectsBody').innerHTML = list.map((p) => {
            const site = p.siteUrl
                ? `<a href="${esc(p.siteUrl)}" target="_blank" rel="noopener">${esc(p.customDomain || p.railwayDomain)}</a>`
                : '<span class="vpj-muted">—</span>';
            const railway = p.railwayProjectId
                ? `<a href="${esc(p.railwayProjectUrl)}" target="_blank" rel="noopener">${esc(p.railwayProjectName || 'Proyecto')}</a><span class="sub">leído ${esc(ago(p.lastSyncedAt))}</span>`
                : '<span class="vpj-muted">Sin vincular</span>';
            const usage = p.railwayProjectId
                ? `${usd(p.lastRailwayUsd)}<span class="sub">incluye ${usd(p.includedRailwayUsd)} · ${(p.lastBucketGb || 0).toFixed(2)} GB</span>`
                : '<span class="vpj-muted">—</span>';
            const extra = p.railwayProjectId
                ? `${mxn.format(p.estimatedExtrasMxn || 0)}<span class="sub">hosting ${mxn.format(p.estimatedExcessMxn || 0)} · alm. ${mxn.format(p.estimatedStorageMxn || 0)}</span>`
                : '<span class="vpj-muted">—</span>';
            return `<tr data-id="${p.id}">
                <td class="vpj-client-cell"><strong>${esc(p.company || p.email)}</strong><span>${esc(p.email)} · ${esc(p.planName)}</span>${payTag(p)}</td>
                <td><span class="vpj-status ${esc(p.status)}">${esc(STATUS[p.status] || p.status)}</span></td>
                <td>${railway}</td>
                <td class="vpj-domain">${site}</td>
                <td class="num">${usage}</td>
                <td class="num">${extra}</td>
                <td class="num"><div class="vpj-row-actions">
                    ${p.railwayProjectId ? `<button type="button" class="vpa-icon-btn vpj-sync" data-act="sync" title="Leer consumo ahora"><svg viewBox="0 0 24 24"><polyline points="23 4 23 10 17 10"/><polyline points="1 20 1 14 7 14"/><path d="M3.51 9a9 9 0 0 1 14.85-3.36L23 10M1 14l4.64 4.36A9 9 0 0 0 20.49 15"/></svg></button>
                    <button type="button" class="vpa-icon-btn" data-act="charges" title="Cobros de consumo"><svg viewBox="0 0 24 24"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><polyline points="14 2 14 8 20 8"/><line x1="16" y1="13" x2="8" y2="13"/><line x1="16" y1="17" x2="8" y2="17"/></svg></button>` : ''}
                    <button type="button" class="btn small ${p.railwayProjectId ? '' : 'solid'}" data-act="edit">${p.railwayProjectId ? 'Editar' : 'Vincular'}</button>
                </div></td>
            </tr>`;
        }).join('');
    }

    // Estado del cobro del software y si también tiene agente de WhatsApp
    const PAY = { active: ['ok', 'Al corriente'], past_due: ['warn', 'Pago atrasado'], inactive: ['off', 'Sin pagar'], canceled: ['off', 'Cancelado'] };
    const AGENT = { gratuito: 'Gratuito', proton: 'Protón', neutron: 'Neutrón', electron: 'Electrón' };
    function payTag(p) {
        const [cls, label] = PAY[p.subscriptionStatus] || PAY.inactive;
        const next = p.subscriptionStatus === 'active' && p.nextChargeAt
            ? ` · ${new Date(p.nextChargeAt).toLocaleDateString('es-MX', { day: 'numeric', month: 'short' })}` : '';
        const agent = p.agentPlan ? `<em class="vpj-tag agent">+ Agente ${esc(AGENT[p.agentPlan] || p.agentPlan)}</em>` : '';
        return `<span class="vpj-tags"><em class="vpj-tag ${cls}">${esc(label + next)}</em>${agent}</span>`;
    }

    // ── Modales ─────────────────────────────────────────
    function openModal(id) { $(id).classList.add('open'); }
    function closeModal(el) { el.closest('.admin-modal-overlay').classList.remove('open'); }

    function openProject(p) {
        current = p;
        $('modalClient').innerHTML = `<strong>${esc(p.company || p.email)}</strong> · ${esc(p.email)} · ${esc(p.planName)}`;
        $('fProject').value = p.railwayProjectId ? p.railwayProjectUrl : '';
        $('fCustomDomain').value = p.customDomain || '';
        $('fStatus').value = p.status;
        $('fNotes').value = p.notes || '';
        $('linkSteps').hidden = !!p.railwayProjectId;
        $('linkBtn').textContent = p.railwayProjectId ? 'Volver a leer de Railway' : 'Vincular proyecto';
        showLinked(p);
        openModal('projectModal');
        if (!p.railwayProjectId) setTimeout(() => $('fProject').focus(), 150);
    }

    function showLinked(p) {
        $('linkedInfo').hidden = !p.railwayProjectId;
        if (!p.railwayProjectId) return;
        $('linkedName').textContent = p.railwayProjectName || p.railwayProjectId;
        $('linkedName').href = p.railwayProjectUrl;
        const d = p.railwayDomain;
        $('linkedDomain').textContent = d || 'Sin dominio todavía (genéralo en Railway → Settings → Networking)';
        if (d) $('linkedDomain').href = 'https://' + d; else $('linkedDomain').removeAttribute('href');
        $('linkedBucket').textContent = p.hasBucket ? `Sí · ${(p.lastBucketGb || 0).toFixed(2)} GB` : 'No tiene bucket';
    }

    async function link() {
        const btn = $('linkBtn');
        btn.disabled = true;
        btn.textContent = 'Leyendo Railway…';
        try {
            const res = await fetch(`${API}/${current.id}/link`, {
                method: 'POST', credentials: 'include',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ project: $('fProject').value }),
            });
            const data = await res.json().catch(() => ({}));
            if (!res.ok) throw new Error(data.error || 'No se pudo vincular');
            replace(data.project);
            current = { ...current, ...data.project };
            $('fCustomDomain').value = current.customDomain || '';
            $('fStatus').value = current.status;
            $('linkSteps').hidden = true;
            showLinked(current);
            toast('Proyecto vinculado');
        } catch (e) {
            toast(e.message, true);
        } finally {
            btn.disabled = false;
            btn.textContent = current?.railwayProjectId ? 'Volver a leer de Railway' : 'Vincular proyecto';
        }
    }

    async function saveProject() {
        const btn = $('saveProjectBtn');
        btn.disabled = true;
        try {
            const res = await fetch(`${API}/${current.id}`, {
                method: 'PUT', credentials: 'include',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ customDomain: $('fCustomDomain').value, notes: $('fNotes').value, status: $('fStatus').value }),
            });
            const data = await res.json().catch(() => ({}));
            if (!res.ok) throw new Error(data.error || 'No se pudo guardar');
            replace(data.project);
            closeModal($('saveProjectBtn'));
            toast('Guardado');
        } catch (e) {
            toast(e.message, true);
        } finally {
            btn.disabled = false;
        }
    }

    async function sync(p, btn) {
        btn.classList.add('is-busy');
        btn.disabled = true;
        try {
            const res = await fetch(`${API}/${p.id}/sync`, { method: 'POST', credentials: 'include' });
            const data = await res.json().catch(() => ({}));
            if (!res.ok) throw new Error(data.error || 'No se pudo leer el consumo');
            replace(data.project);
            toast('Consumo actualizado');
        } catch (e) {
            toast(e.message, true);
            btn.classList.remove('is-busy');
            btn.disabled = false;
        }
    }

    async function showCharges(p) {
        $('chargesTitle').textContent = `Cobros de consumo · ${p.company || p.email}`;
        $('chargesBody').innerHTML = '<tr><td colspan="5" class="vpj-muted">Cargando…</td></tr>';
        openModal('chargesModal');
        try {
            const res = await fetch(`${API}/${p.id}/charges`, { credentials: 'include' });
            const data = await res.json();
            const rows = data.charges || [];
            $('chargesBody').innerHTML = rows.length ? rows.map((c) => `<tr>
                <td>${esc(fmtDate(c.periodStart))} – ${esc(fmtDate(c.periodEnd))}</td>
                <td class="num">${usd(c.railwayUsd)}<span class="sub">incluye ${usd(c.includedUsd)}</span></td>
                <td class="num">${mxn.format(c.excessMxn)}</td>
                <td class="num">${mxn.format(c.storageMxn)}<span class="sub">${(c.bucketGb || 0).toFixed(2)} GB</span></td>
                <td class="num"><b>${mxn.format(c.totalMxn)}</b></td>
            </tr>`).join('') : '<tr><td colspan="5" class="vpj-muted">Todavía no hay cobros. El primero se agrega en su siguiente renovación.</td></tr>';
        } catch (_) {
            $('chargesBody').innerHTML = '<tr><td colspan="5" class="vpj-muted">No se pudieron cargar.</td></tr>';
        }
    }

    async function addClient() {
        const btn = $('addSaveBtn');
        btn.disabled = true;
        try {
            const res = await fetch(API, {
                method: 'POST', credentials: 'include',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ email: $('fEmail').value }),
            });
            const data = await res.json().catch(() => ({}));
            if (!res.ok) throw new Error(data.error || 'No se pudo agregar');
            closeModal(btn);
            toast('Cliente agregado');
            load();
        } catch (e) {
            toast(e.message, true);
        } finally {
            btn.disabled = false;
        }
    }

    function replace(p) {
        const i = projects.findIndex((x) => x.id === p.id);
        if (i >= 0) projects[i] = { ...projects[i], ...p };
        render();
    }

    // ── Aviso ───────────────────────────────────────────
    let toastTimer;
    function toast(msg, isError = false) {
        const t = $('toast');
        t.textContent = msg;
        t.classList.toggle('error', isError);
        t.classList.add('show');
        clearTimeout(toastTimer);
        toastTimer = setTimeout(() => t.classList.remove('show'), 3200);
    }

    // ── Eventos ─────────────────────────────────────────
    document.addEventListener('DOMContentLoaded', () => {
        $('statusChips').addEventListener('click', (e) => {
            const b = e.target.closest('button[data-status]');
            if (!b) return;
            filter = b.dataset.status;
            $('statusChips').querySelectorAll('button').forEach((x) => x.classList.toggle('is-on', x === b));
            render();
        });

        $('projectsBody').addEventListener('click', (e) => {
            const btn = e.target.closest('[data-act]');
            if (!btn) return;
            const p = projects.find((x) => x.id === Number(btn.closest('tr').dataset.id));
            if (!p) return;
            if (btn.dataset.act === 'edit') openProject(p);
            if (btn.dataset.act === 'sync') sync(p, btn);
            if (btn.dataset.act === 'charges') showCharges(p);
        });

        document.querySelectorAll('[data-close-modal]').forEach((b) => b.addEventListener('click', () => closeModal(b)));
        document.querySelectorAll('.admin-modal-overlay').forEach((ov) => {
            ov.addEventListener('click', (e) => { if (e.target === ov) ov.classList.remove('open'); });
        });
        document.addEventListener('keydown', (e) => {
            if (e.key === 'Escape') document.querySelectorAll('.admin-modal-overlay.open').forEach((ov) => ov.classList.remove('open'));
        });

        $('linkBtn').addEventListener('click', link);
        $('fProject').addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); link(); } });
        $('saveProjectBtn').addEventListener('click', saveProject);
        $('addClientBtn').addEventListener('click', () => { $('fEmail').value = ''; openModal('addModal'); setTimeout(() => $('fEmail').focus(), 150); });
        $('addSaveBtn').addEventListener('click', addClient);

        load();
    });
})();