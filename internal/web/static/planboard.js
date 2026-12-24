// PK95 PlanBoard: what only PlanBoard does, in plain JS on top of pk95-ui.js (PK95 Design), which
// brings dialogs, confirm, toast, tables, tabs, switches and the connection notice. The board is
// drawn here from /api/board; the other pages render on the server and their actions call
// /api/* with the session cookie and the CSRF token, then reload the page part [data-page].
(() => {
    'use strict';

    const $ = (sel, root = document) => root.querySelector(sel);
    const $$ = (sel, root = document) => [...root.querySelectorAll(sel)];
    const ui = () => window.pk95ui;
    const toast = (kind, text) => ui().toast(kind, text);
    const el = (tag, cls, text) => {
        const n = document.createElement(tag);
        if (cls) n.className = cls;
        if (text !== undefined) n.textContent = text;
        return n;
    };
    const sprite = () => ($('svg.pk-icon use')?.getAttribute('href') || '/ui/icons.svg').split('#')[0];
    const icon = (name) => '<svg class="pk-icon" aria-hidden="true"><use href="' + sprite() + '#' + name + '"/></svg>';

    // ------------------------------------------------------------------ words and dates

    const KINDS = { feature: 'Feature', improvement: 'Verbesserung', bug: 'Fehler', task: 'Aufgabe' };
    const PRIORITIES = { low: 'Niedrig', normal: 'Normal', high: 'Hoch', critical: 'Kritisch' };
    const DAY = 86400000;
    const dateShort = new Intl.DateTimeFormat('de-DE', { day: '2-digit', month: '2-digit' });
    const dateLong = new Intl.DateTimeFormat('de-DE', { day: 'numeric', month: 'long', year: 'numeric' });
    const stampFmt = new Intl.DateTimeFormat('de-DE', { day: '2-digit', month: '2-digit', year: 'numeric', hour: '2-digit', minute: '2-digit' });
    const today = () => { const d = new Date(); return new Date(d.getFullYear(), d.getMonth(), d.getDate()); };
    const parseDay = (s) => { const [y, m, d] = String(s).split('-').map(Number); return new Date(y, m - 1, d); };
    const when = (s) => (s ? stampFmt.format(new Date(s * 1000)) : '');

    // ------------------------------------------------------------------ the API

    class ApiError extends Error {
        constructor(status, message, data) {
            super(message);
            this.status = status;
            this.data = data;
        }
    }

    const csrf = () => $('meta[name="csrf-token"]')?.content || $('input[name="csrf_token"]')?.value || '';

    // api: JSON in and out. Without a connection the design's notice appears; an expired session
    // (401) goes to the login, or with unsaved input shows a notice (loggedOut). Signed in again in
    // another tab, a refused write fetches the new CSRF token and is sent once more.
    async function api(path, { method = 'GET', body, again = false } = {}) {
        const headers = { Accept: 'application/json', 'X-CSRF-Token': csrf() };
        if (body !== undefined) headers['Content-Type'] = 'application/json';
        let res;
        try {
            res = await fetch(path, { method, credentials: 'same-origin', headers, body: body === undefined ? undefined : JSON.stringify(body) });
        } catch {
            ui().checkConnection();
            throw new ApiError(0, 'PK95 PlanBoard ist gerade nicht erreichbar. Deine Eingaben bleiben stehen.');
        }
        const text = await res.text();
        let data = null;
        try { data = text ? JSON.parse(text) : null; } catch { data = text; }
        if (res.status === 401 && !path.startsWith('/login')) loggedOut();
        if (res.status === 403 && method !== 'GET' && !again && !path.startsWith('/login') && await freshToken()) {
            return api(path, { method, body, again: true });
        }
        if (res.status >= 502) ui().checkConnection();
        if (res.ok) $('[data-logged-out]')?.remove();
        if (!res.ok) throw new ApiError(res.status, (data && typeof data === 'object' && (data.error || data.message)) || 'Fehler ' + res.status + '.', data);
        return data;
    }

    // ------------------------------------------------------------------ unsaved input

    // unsaved: an open dialog with changes (pk95-ui marks it), a quick card being typed
    const unsaved = () => !!document.querySelector('dialog[open][data-dirty], [data-page] form[data-dirty]')
        || !!$$('[data-quick-input]').find((i) => i.value.trim() !== '');

    // loggedOut: the session is gone (a restart, idle too long). With unsaved input the page stays
    // and says so, the login opens beside it; otherwise straight to the login.
    function loggedOut() {
        if (!unsaved()) {
            location.href = '/login';
            return;
        }
        if ($('[data-logged-out]')) return;
        const note = el('div', 'pk-note pk-note--red');
        note.setAttribute('role', 'alert');
        note.dataset.loggedOut = '';
        note.innerHTML = '<div><b>Du bist abgemeldet</b>Kopiere deine Eingaben und melde dich neu an.</div>' +
            '<a class="pk-btn pk-btn--plain pk-btn--small" href="/login" target="_blank" rel="noopener">Neu anmelden</a>';
        ($('dialog[open] .pk-dialog__body') || $('[data-page]'))?.prepend(note);
    }

    // freshToken: the CSRF token of the current session (after signing in again in another tab);
    // true when it changed.
    async function freshToken() {
        try {
            const res = await fetch(location.pathname, { credentials: 'same-origin', headers: { Accept: 'text/html' } });
            if (!res.ok || res.redirected) return false;
            const token = new DOMParser().parseFromString(await res.text(), 'text/html').querySelector('meta[name="csrf-token"]')?.content;
            const meta = $('meta[name="csrf-token"]');
            if (!token || !meta || token === meta.content) return false;
            meta.content = token;
            $$('input[name="csrf_token"]').forEach((i) => { i.value = token; });
            return true;
        } catch {
            return false;
        }
    }

    // busy: the button turns busy while fn runs (site/bausteine/knoepfe.html → Beschäftigt).
    async function busy(button, fn) {
        if (button?.disabled) return undefined;
        button?.setAttribute('aria-busy', 'true');
        if (button) button.disabled = true;
        try {
            return await fn();
        } finally {
            button?.removeAttribute('aria-busy');
            if (button) button.disabled = false;
        }
    }

    // ------------------------------------------------------------------ field errors

    let errorIDs = 0;
    function clearErrors(form) {
        $$('[data-error]', form).forEach((slot) => { slot.hidden = true; slot.textContent = ''; });
        $$('[aria-invalid="true"]', form).forEach((c) => c.removeAttribute('aria-invalid'));
    }

    // fieldError: the message under the field (site/bausteine/formulare.html); false without a slot
    function fieldError(form, key, msg) {
        const slot = form.querySelector('[data-error="' + CSS.escape(key) + '"]');
        if (!slot) return false;
        slot.id ||= 'pb-error-' + ++errorIDs;
        slot.innerHTML = icon('warn');
        slot.append(' ' + msg);
        slot.hidden = false;
        const control = form.querySelector('[name="' + CSS.escape(key) + '"]:not([disabled])');
        if (control) {
            control.setAttribute('aria-invalid', 'true');
            control.setAttribute('aria-describedby', slot.id);
        }
        return true;
    }

    // fail: field errors of a 422 at their fields, everything else as a message
    function fail(e, form) {
        if (e?.status === 401) return; // loggedOut() already says so, beside the input
        const fields = e?.status === 422 && e.data && typeof e.data === 'object' ? e.data.fields : null;
        if (form && fields && Object.keys(fields).length > 0) {
            let shown = false;
            let first = null;
            for (const [k, v] of Object.entries(fields)) {
                if (fieldError(form, k, v)) {
                    shown = true;
                    first ||= form.querySelector('[name="' + CSS.escape(k) + '"]');
                }
            }
            if (shown) { first?.focus(); return; }
        }
        toast('error', e?.message || 'PK95 PlanBoard antwortet nicht.');
    }

    document.addEventListener('input', (e) => {
        const control = e.target;
        if (!(control instanceof Element) || control.getAttribute('aria-invalid') !== 'true') return;
        const slot = control.form?.querySelector('[data-error="' + CSS.escape(control.name) + '"]');
        if (slot) { slot.hidden = true; control.removeAttribute('aria-invalid'); }
    });

    // required: the fields marked required that are empty get their message; false then
    function required(form) {
        let ok = true;
        for (const c of $$('[required]', form)) {
            if (c.value.trim() !== '') continue;
            const label = form.querySelector('label[for="' + c.id + '"]')?.textContent.trim() || 'Dieses Feld';
            fieldError(form, c.name, 'Bitte ' + label + ' angeben.');
            if (ok) c.focus();
            ok = false;
        }
        return ok;
    }

    // ------------------------------------------------------------------ swap (server pages)

    // swap: loads the page again and replaces [data-page]; open dialogs and unsaved forms stop it.
    async function swap() {
        let res;
        try {
            res = await fetch(location.pathname + location.search, { credentials: 'same-origin', headers: { Accept: 'text/html' } });
        } catch {
            ui().checkConnection();
            return;
        }
        if (res.redirected && new URL(res.url).pathname === '/login') { loggedOut(); return; }
        if (res.status >= 500) ui().checkConnection();
        if (!res.ok) return;
        const doc = new DOMParser().parseFromString(await res.text(), 'text/html');
        const next = doc.querySelector('[data-page]');
        const now = $('[data-page]');
        if (!next || !now) return;
        now.replaceWith(document.adoptNode(next));
        startPage();
    }

    // ------------------------------------------------------------------ sidebar: only icons

    // The third stage on wide screens (static/menu.js sets it before the first paint): only icons,
    // the names as tooltips. Shown and hidden are pk95-ui's menu button.
    function iconsStage(on) {
        document.documentElement.classList.toggle('pb-menu-icons', on);
        try { localStorage.setItem('pb-menu-icons', on ? '1' : '0'); } catch { /* locked storage */ }
        const button = $('[data-pb-icons]');
        if (button) {
            const text = on ? 'Namen zeigen' : 'Nur Symbole zeigen';
            button.setAttribute('aria-pressed', String(on));
            button.setAttribute('aria-label', text);
            button.dataset.pkTip = text;
        }
        $$('.pk-nav a[data-pb-label]').forEach((a) => {
            if (on) a.dataset.pkTip = a.dataset.pbLabel; else delete a.dataset.pkTip;
        });
    }

    // ------------------------------------------------------------------ the board

    const CARD_FIELDS = ['title', 'description', 'product_id', 'column_id', 'kind', 'priority', 'due', 'release', 'labels', 'checklist'];
    const LIVE_SECONDS = 15;

    // snapshot: a card's editable fields as the API takes them: the base a save says it started from
    function snapshot(card) {
        return {
            title: card.title, description: card.description, product_id: card.product_id || 0,
            column_id: card.column_id, kind: card.kind, priority: card.priority, due: card.due || '',
            release: card.release || '', labels: [...card.labels],
            checklist: card.checklist.map((i) => ({ text: i.text, done: !!i.done })),
        };
    }
    const sameValue = (a, b) => JSON.stringify(a) === JSON.stringify(b);

    function board(page) {
        if (page.dataset.ready) return;
        page.dataset.ready = '1';
        const area = $('[data-board]', page);
        const dlg = $('[data-card-dialog]', page);
        const form = $('[data-card-form]', dlg);
        const st = { columns: [], products: [], cards: [], filter: { product: 'all', kind: '', q: '' }, drag: null, quick: null, dialog: null, liveTimer: null };

        // shown: the last answer drawn (live draws only when it differs); gen counts own changes,
        // inflight how many are still on their way
        let shown = '';
        let gen = 0;
        let inflight = 0;
        const apply = (data) => {
            shown = JSON.stringify(data || null);
            st.columns = data?.columns || [];
            st.products = data?.products || [];
            st.cards = data?.cards || [];
        };
        try { apply(JSON.parse($('#pb-data', page).textContent)); } catch { apply(null); }
        // own: an own change (move, save, quick add, delete); a live answer asked before it is dropped
        async function own(fn) {
            gen++;
            inflight++;
            try { return await fn(); } finally { inflight--; gen++; }
        }

        // -- lookups
        const productOf = (card) => (card.product_id ? st.products.find((p) => p.id === card.product_id) || null : null);
        const inColumn = (colId) => st.cards.filter((c) => c.column_id === colId).sort((a, b) => a.position - b.position || a.id - b.id);
        const matches = (card) => {
            const p = productOf(card);
            const f = st.filter;
            if (p && p.archived && f.product !== String(p.id)) return false;
            if (f.product === 'none' && card.product_id) return false;
            if (!['all', 'none'].includes(f.product) && String(card.product_id) !== f.product) return false;
            if (f.kind && card.kind !== f.kind) return false;
            const q = f.q.trim().toLowerCase();
            if (q) {
                const hay = [card.title, card.description, card.release, ...card.labels, p ? p.name : ''].join(' ').toLowerCase();
                if (!q.split(/\s+/).every((w) => hay.includes(w))) return false;
            }
            return true;
        };
        const visible = (colId) => inColumn(colId).filter(matches);
        const quickProduct = () => (['all', 'none'].includes(st.filter.product) ? 0 : Number(st.filter.product));

        // -- filters and their address (?product=…&kind=…&q=…)
        const fProduct = $('[data-filter-product]', page);
        const fKind = $('[data-filter-kind]', page);
        const fQ = $('[data-filter-q]', page);
        const fillProducts = () => {
            const keep = st.filter.product;
            const list = st.products.filter((p) => !p.archived || String(p.id) === keep);
            fProduct.replaceChildren(new Option('Alle Produkte', 'all'), new Option('Ohne Produkt', 'none'),
                ...list.map((p) => new Option(p.name + (p.archived ? ' (archiviert)' : ''), String(p.id))));
            fProduct.value = keep;
            fProduct.dispatchEvent(new CustomEvent('pk-sync'));
        };
        const writeAddress = () => {
            const u = new URL(location.href);
            const set = (k, v, empty) => { if (v && v !== empty) u.searchParams.set(k, v); else u.searchParams.delete(k); };
            set('product', st.filter.product, 'all');
            set('kind', st.filter.kind, '');
            set('q', st.filter.q.trim(), '');
            history.replaceState(null, '', u);
            try { localStorage.setItem('pk95planboard-product', st.filter.product); } catch { /* locked storage */ }
        };
        {
            const q = new URLSearchParams(location.search);
            let product = q.get('product');
            if (product === null) { try { product = localStorage.getItem('pk95planboard-product'); } catch { product = null; } }
            if (product === 'none' || (product && st.products.some((p) => String(p.id) === product))) st.filter.product = product;
            if (KINDS[q.get('kind')]) st.filter.kind = q.get('kind');
            st.filter.q = q.get('q') || '';
            fKind.value = st.filter.kind;
            fQ.value = st.filter.q;
        }
        fProduct.addEventListener('change', () => { st.filter.product = fProduct.value; writeAddress(); render(); });
        fKind.addEventListener('change', () => { st.filter.kind = fKind.value; writeAddress(); render(); });
        let qTimer = null;
        fQ.addEventListener('input', () => {
            clearTimeout(qTimer);
            qTimer = setTimeout(() => { st.filter.q = fQ.value; writeAddress(); render(); }, 150);
        });

        // -- drawing
        function countNode(col) {
            const all = inColumn(col.id).length;
            const shown = visible(col.id).length;
            const text = shown === all ? String(all) : shown + ' von ' + all;
            if (!col.wip_limit) return Object.assign(el('span', 'pb-col__count', text), { title: all === 1 ? '1 Karte' : all + ' Karten' });
            const box = el('span', 'pb-name');
            if (shown !== all) box.append(el('span', 'pb-col__count', shown + ' von ' + all));
            const over = all > col.wip_limit;
            const badge = el('span', 'pk-badge' + (over ? ' pk-badge--yellow' : ''), all + ' / ' + col.wip_limit + (over ? ' über Limit' : ''));
            badge.dataset.pkTip = over ? 'WIP-Limit überschritten: ' + all + ' von höchstens ' + col.wip_limit : all + ' von höchstens ' + col.wip_limit + ' Karten';
            badge.dataset.wip = over ? 'over' : all === col.wip_limit ? 'full' : 'ok';
            box.append(badge);
            return box;
        }

        function dueNode(card, col) {
            if (!card.due) return null;
            const d = Math.round((parseDay(card.due) - today()) / DAY);
            const span = el('span', 'pb-meta');
            let text = d === 0 ? 'heute' : d === 1 ? 'morgen' : d === -1 ? 'gestern' : dateShort.format(parseDay(card.due));
            let tip = 'Fällig am ' + dateLong.format(parseDay(card.due));
            if (!col.done && d < 0) {
                span.classList.add('pb-meta--late');
                text = 'überfällig, ' + text;
                tip += ', überfällig seit ' + -d + (d === -1 ? ' Tag' : ' Tagen');
            } else if (!col.done && d <= 3) {
                span.classList.add('pb-meta--soon');
                text = 'fällig ' + text;
            }
            span.innerHTML = icon('calendar');
            span.append(text);
            span.dataset.pkTip = tip;
            span.dataset.due = !col.done && d < 0 ? 'late' : !col.done && d <= 3 ? 'soon' : 'ok';
            return span;
        }

        function cardNode(card, col) {
            const n = el('article', 'pb-card');
            n.tabIndex = 0;
            n.draggable = true;
            n.dataset.card = String(card.id);
            n.setAttribute('aria-label', card.title + ', ' + KINDS[card.kind] + ', ' + col.name);
            n.setAttribute('aria-keyshortcuts', 'Shift+ArrowLeft Shift+ArrowRight');
            const p = productOf(card);
            if (p) {
                const line = el('div', 'pb-card__product pb-name');
                const dot = el('span', 'pb-dot');
                dot.dataset.color = p.color;
                dot.setAttribute('aria-hidden', 'true');
                line.append(dot, el('span', '', p.name));
                n.append(line);
            }
            n.append(el('h3', 'pb-card__title', card.title));
            const meta = el('div', 'pb-card__meta');
            meta.append(el('span', 'pk-tag', KINDS[card.kind] || card.kind));
            if (card.priority === 'high') meta.append(el('span', 'pk-badge pk-badge--yellow', 'Hoch'));
            else if (card.priority === 'critical') meta.append(el('span', 'pk-badge pk-badge--red', 'Kritisch'));
            else if (card.priority === 'low') meta.append(el('span', 'pk-tag', 'Niedrig'));
            const due = dueNode(card, col);
            if (due) meta.append(due);
            if (card.checklist.length) {
                const done = card.checklist.filter((i) => i.done).length;
                const all = done === card.checklist.length;
                const span = el('span', 'pb-meta' + (all ? ' pb-meta--done' : ''));
                span.innerHTML = icon('check');
                span.append(done + '/' + card.checklist.length);
                span.dataset.pkTip = 'Checkliste: ' + done + ' von ' + card.checklist.length + ' erledigt';
                meta.append(span);
            }
            if (card.release) {
                const span = el('span', 'pb-meta');
                span.innerHTML = icon('rocket');
                span.append(el('span', 'pk-mono', card.release));
                span.dataset.pkTip = 'Release ' + card.release;
                meta.append(span);
            }
            for (const l of card.labels) meta.append(el('span', 'pk-tag', l));
            n.append(meta);
            return n;
        }

        function columnNode(col) {
            const sec = el('section', 'pb-col');
            sec.dataset.col = String(col.id);
            sec.setAttribute('aria-label', 'Spalte ' + col.name);
            const head = el('header', 'pb-col__head');
            head.append(el('h2', '', col.name), countNode(col));
            const add = el('button', 'pk-iconbtn');
            add.type = 'button';
            add.dataset.newIn = String(col.id);
            add.setAttribute('aria-label', 'Karte in ' + col.name + ' hinzufügen');
            add.dataset.pkTip = 'Karte hinzufügen';
            add.innerHTML = icon('plus');
            head.append(add);
            const list = el('div', 'pb-col__cards');
            list.dataset.drop = String(col.id);
            const cards = visible(col.id);
            for (const c of cards) list.append(cardNode(c, col));
            if (!cards.length) list.append(el('p', 'pb-col__empty', inColumn(col.id).length ? 'Keine passenden Karten' : 'Noch keine Karten'));
            sec.append(head, list);
            if (st.quick === col.id) {
                const f = el('form', 'pb-quick');
                f.dataset.quickForm = String(col.id);
                f.innerHTML = '<label class="pk-sr" for="pb-quick-' + col.id + '">Titel der neuen Karte</label>' +
                    '<input class="pk-input" id="pb-quick-' + col.id + '" type="text" maxlength="200" autocomplete="off" placeholder="Titel der neuen Karte" data-quick-input>' +
                    '<div class="pk-actions"><button type="submit" class="pk-btn pk-btn--small">Hinzufügen</button><button type="button" class="pk-btn pk-btn--plain pk-btn--small" data-quick-cancel>Fertig</button></div>';
                sec.append(f);
            } else {
                const b = el('button', 'pk-btn pk-btn--plain pk-btn--small pb-add');
                b.type = 'button';
                b.dataset.quick = String(col.id);
                b.innerHTML = icon('plus') + ' Karte';
                sec.append(b);
            }
            return sec;
        }

        // render: the whole board; focus, the quick field (text and caret) and the scroll position stay
        function render() {
            const active = document.activeElement;
            const focusCard = active?.closest?.('[data-card]')?.dataset.card;
            const quickInput = active?.matches?.('[data-quick-input]') ? active : null;
            const quickText = $('[data-quick-input]', area)?.value || '';
            const caret = quickInput ? [quickInput.selectionStart, quickInput.selectionEnd] : null;
            const scroll = area.scrollLeft;
            const pageY = window.scrollY;
            area.replaceChildren(...st.columns.map(columnNode));
            area.scrollLeft = scroll;
            if (window.scrollY !== pageY) window.scrollTo({ top: pageY });
            const q = $('[data-quick-input]', area);
            if (q) {
                q.value = quickText;
                if (quickInput) { q.focus(); try { q.setSelectionRange(...caret); } catch { /* not a text field */ } }
            }
            if (focusCard) area.querySelector('[data-card="' + focusCard + '"]')?.focus();
            fillProducts();
            $('[data-label-suggestions]', page).replaceChildren(...[...new Set(st.cards.flatMap((c) => c.labels))]
                .sort((a, b) => a.localeCompare(b, 'de')).map((l) => new Option(l)));
        }

        const replace = (card) => {
            const i = st.cards.findIndex((c) => c.id === card.id);
            if (i >= 0) st.cards.splice(i, 1, card); else st.cards.push(card);
        };

        async function reload() {
            try {
                apply(await api('/api/board'));
                render();
            } catch (e) {
                if (e.status) toast('error', e.message);
            }
        }

        // -- live: other people and the MCP server change cards too
        // a drag whose card is gone (dragend never came) does not hold the board for good
        const dragging = () => {
            if (st.drag && !$('.is-dragging', area) && Date.now() - st.drag.at > 1000) st.drag = null;
            return !!st.drag;
        };
        const pageBusy = () => document.hidden || !!document.querySelector('dialog[open]') || dragging()
            || !!$$('[data-quick-input]').find((i) => i.value.trim() !== '' || i === document.activeElement);
        function scheduleLive() {
            clearTimeout(st.liveTimer);
            st.liveTimer = setTimeout(live, LIVE_SECONDS * 1000);
        }
        async function live() {
            if (!page.isConnected) return;
            clearTimeout(st.liveTimer);
            if (!pageBusy() && !inflight) {
                const asked = gen;
                try {
                    const data = await api('/api/board');
                    if (asked === gen && !inflight && !pageBusy() && JSON.stringify(data) !== shown) {
                        apply(data);
                        render();
                    }
                } catch { /* api showed the connection notice or the login */ }
            }
            scheduleLive();
        }
        document.addEventListener('pk-online', () => { if (!pageBusy()) live(); });
        document.addEventListener('visibilitychange', () => { if (!document.hidden && !pageBusy()) live(); });

        // -- moving
        async function moveTo(card, colId, beforeId) {
            const from = card.column_id;
            const target = inColumn(colId).filter((c) => c.id !== card.id);
            let index = beforeId ? target.findIndex((c) => c.id === beforeId) : target.length;
            if (index < 0) index = target.length;
            if (from === colId && inColumn(colId).findIndex((c) => c.id === card.id) === index) return;
            target.splice(index, 0, card);
            card.column_id = colId;
            target.forEach((c, i) => { c.position = i; });
            if (from !== colId) inColumn(from).forEach((c, i) => { c.position = i; });
            render();
            try {
                replace(await own(() => api('/api/cards/' + card.id + '/move', { method: 'POST', body: { column_id: colId, index } })));
                const col = st.columns.find((c) => c.id === colId);
                if (from !== colId && col && col.wip_limit && inColumn(colId).length > col.wip_limit) {
                    toast('error', '„' + col.name + '“ hat jetzt mehr Karten als das WIP-Limit (' + col.wip_limit + ').');
                }
            } catch (e) {
                toast('error', e.message);
                await reload();
            }
        }
        async function shift(card, step) {
            const i = st.columns.findIndex((c) => c.id === card.column_id);
            const next = st.columns[i + step];
            if (!next) return;
            const first = inColumn(next.id)[0];
            await moveTo(card, next.id, first ? first.id : null);
            area.querySelector('[data-card="' + card.id + '"]')?.focus();
        }

        // -- drag and drop (mouse); keyboard: Shift + arrow; phones: "Spalte" in the dialog
        let justDragged = false;
        const placeholder = el('div', 'pb-placeholder');
        placeholder.setAttribute('aria-hidden', 'true');
        area.addEventListener('dragstart', (e) => {
            const node = e.target.closest?.('[data-card]');
            if (!node) return;
            st.quick = null;
            e.dataTransfer.effectAllowed = 'move';
            e.dataTransfer.setData('text/plain', node.dataset.card);
            gen++; // a live answer asked before the drag would put the card back
            st.drag = { id: Number(node.dataset.card), col: null, before: null, after: null, at: Date.now() };
            requestAnimationFrame(() => node.classList.add('is-dragging'));
        });
        const dragDone = () => {
            if (!st.drag) return;
            gen++;
            placeholder.remove();
            $$('.is-dragging', area).forEach((n) => n.classList.remove('is-dragging'));
            st.drag = null;
        };
        document.addEventListener('dragend', dragDone);
        document.addEventListener('drop', () => setTimeout(dragDone, 0));
        area.addEventListener('dragend', () => {
            gen++;
            placeholder.remove();
            $$('.is-dragging', area).forEach((n) => n.classList.remove('is-dragging'));
            st.drag = null;
            justDragged = true;
            setTimeout(() => { justDragged = false; }, 0);
        });
        area.addEventListener('dragover', (e) => {
            const list = e.target.closest?.('[data-drop]');
            if (!st.drag || !list) return;
            e.preventDefault();
            e.dataTransfer.dropEffect = 'move';
            const others = $$('[data-card]', list).filter((n) => Number(n.dataset.card) !== st.drag.id);
            let before = null;
            for (const n of others) {
                const r = n.getBoundingClientRect();
                if (e.clientY < r.top + r.height / 2) { before = n; break; }
            }
            st.drag.col = Number(list.dataset.drop);
            st.drag.before = before ? Number(before.dataset.card) : null;
            st.drag.after = !before && others.length ? Number(others[others.length - 1].dataset.card) : null;
            $('.pb-col__empty', list)?.remove();
            if (before) list.insertBefore(placeholder, before); else list.append(placeholder);
        });
        area.addEventListener('dragleave', (e) => {
            const list = e.target.closest?.('[data-drop]');
            if (list && !list.contains(e.relatedTarget)) { placeholder.remove(); if (st.drag) st.drag.col = null; }
        });
        area.addEventListener('drop', (e) => {
            const d = st.drag;
            if (!d || !e.target.closest?.('[data-drop]')) return;
            e.preventDefault();
            placeholder.remove();
            st.drag = null;
            const card = st.cards.find((c) => c.id === d.id);
            if (!card || d.col === null) { render(); return; }
            // dropped below the last visible card: right after it in the whole column (a filter
            // may hide cards in between)
            let before = d.before;
            if (!before && d.after) {
                const all = inColumn(d.col).filter((c) => c.id !== card.id);
                const k = all.findIndex((c) => c.id === d.after);
                before = all[k + 1] ? all[k + 1].id : null;
            }
            moveTo(card, d.col, before);
        });

        // -- clicks and keys on the board
        area.addEventListener('click', (e) => {
            let hit;
            if ((hit = e.target.closest('[data-new-in]'))) openNew(Number(hit.dataset.newIn));
            else if ((hit = e.target.closest('[data-quick]'))) { st.quick = Number(hit.dataset.quick); render(); $('[data-quick-input]', area)?.focus(); }
            else if (e.target.closest('[data-quick-cancel]')) { st.quick = null; render(); }
            else if ((hit = e.target.closest('[data-card]')) && !justDragged) openCard(st.cards.find((c) => c.id === Number(hit.dataset.card)));
        });
        area.addEventListener('keydown', (e) => {
            const node = e.target.closest?.('[data-card]');
            if (e.key === 'Escape' && e.target.matches?.('[data-quick-input]')) { st.quick = null; render(); return; }
            if (!node || e.target !== node) return;
            const card = st.cards.find((c) => c.id === Number(node.dataset.card));
            if (!card) return;
            if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); openCard(card); }
            else if (e.shiftKey && (e.key === 'ArrowLeft' || e.key === 'ArrowRight')) { e.preventDefault(); shift(card, e.key === 'ArrowLeft' ? -1 : 1); }
        });
        area.addEventListener('submit', async (e) => {
            const f = e.target.closest('[data-quick-form]');
            if (!f) return;
            e.preventDefault();
            const input = $('[data-quick-input]', f);
            const title = input.value.trim();
            if (!title) return;
            await busy(e.submitter, async () => {
                try {
                    const card = await own(() => api('/api/cards', { method: 'POST', body: { column_id: Number(f.dataset.quickForm), product_id: quickProduct(),
                        title, description: '', kind: 'feature', priority: 'normal', due: '', release: '', labels: [], checklist: [] } }));
                    st.cards.push(card);
                    input.value = '';
                    render();
                    $('[data-quick-input]', area)?.focus();
                } catch (x) { toast('error', x.message); }
            });
        });

        // -- the card dialog
        const items = () => st.dialog.items;
        function drawItems() {
            const list = $('[data-checklist-items]', form);
            list.replaceChildren(...items().map((it, i) => {
                const li = el('li');
                li.innerHTML = '<input type="checkbox"><input class="pk-input" type="text" maxlength="200">' +
                    '<button type="button" class="pk-iconbtn pk-iconbtn--red" data-pk-tip="Entfernen">' + icon('trash') + '</button>';
                const [box, text, remove] = li.children;
                box.checked = !!it.done;
                box.setAttribute('aria-label', 'Erledigt: ' + it.text);
                box.addEventListener('change', () => { it.done = box.checked; count(); });
                text.value = it.text;
                text.setAttribute('aria-label', 'Punkt ' + (i + 1));
                text.addEventListener('input', () => { it.text = text.value; });
                remove.setAttribute('aria-label', 'Punkt ' + it.text + ' entfernen');
                remove.addEventListener('click', () => { items().splice(i, 1); dlg.dataset.dirty = '1'; drawItems(); });
                return li;
            }));
            count();
        }
        function count() {
            const n = items().length;
            $('[data-checklist-count]', form).textContent = n ? '(' + items().filter((i) => i.done).length + '/' + n + ')' : '';
        }
        function addItem() {
            const input = $('[data-new-item]', form);
            const text = input.value.trim();
            if (!text) return;
            items().push({ text, done: false });
            input.value = '';
            drawItems();
            input.focus();
        }
        $('[data-add-item]', form).addEventListener('click', addItem);
        $('[data-new-item]', form).addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); addItem(); } });

        function fillSelects(card) {
            const prod = $('[data-card-products]', form);
            const list = st.products.filter((p) => !p.archived || (card && p.id === card.product_id));
            prod.replaceChildren(new Option('Ohne Produkt', '0'), ...list.map((p) => new Option(p.name + (p.archived ? ' (archiviert)' : ''), String(p.id))));
            $('[data-card-columns]', form).replaceChildren(...st.columns.map((c) => new Option(c.name, String(c.id))));
        }
        function setForm(v) {
            const f = form.elements;
            f.title.value = v.title;
            f.product_id.value = String(v.product_id || 0);
            f.column_id.value = String(v.column_id);
            f.kind.value = v.kind;
            f.priority.value = v.priority;
            f.due.value = v.due || '';
            f.release.value = v.release || '';
            f.description.value = v.description || '';
            f.labels.value = (v.labels || []).join(', ');
            st.dialog.items = (v.checklist || []).map((i) => ({ text: i.text, done: !!i.done }));
            drawItems();
            for (const name of ['product_id', 'column_id', 'kind', 'priority', 'due']) f[name].dispatchEvent(new CustomEvent('pk-sync'));
        }
        function openDialog(title, v, card) {
            gen++; // a live answer asked before the dialog opened is old
            st.dialog = { card, base: card ? snapshot(card) : null, items: [] };
            $('[data-card-dialog-title]', dlg).textContent = title;
            clearErrors(form);
            $('[data-logged-out]', dlg)?.remove();
            hideConflicts();
            fillSelects(card);
            setForm(v);
            $('[data-new-item]', form).value = '';
            $('[data-delete-card]', dlg).hidden = !card;
            const stamps = $('[data-card-stamps]', dlg);
            stamps.hidden = !card;
            if (card) {
                let s = 'Angelegt ' + when(card.created_at);
                if (card.updated_at !== card.created_at) s += ' · geändert ' + when(card.updated_at);
                if (card.done_at) s += ' · fertig ' + when(card.done_at);
                stamps.textContent = s;
            }
            delete dlg.dataset.dirty;
            dlg.showModal();
            form.elements.title.focus();
        }
        function openNew(colId) {
            const col = colId || (st.columns.find((c) => !c.done) || st.columns[0])?.id;
            if (!col) return;
            openDialog('Karte hinzufügen', { title: '', description: '', product_id: quickProduct(), column_id: col, kind: 'feature', priority: 'normal', due: '', release: '', labels: [], checklist: [] }, null);
        }
        function openCard(card) {
            if (card) openDialog('Karte bearbeiten', snapshot(card), card);
        }
        dlg.addEventListener('close', () => { st.dialog = null; });
        $('[data-new-card]', page).addEventListener('click', () => openNew(null));

        function body() {
            const f = form.elements;
            const list = items().map((i) => ({ text: i.text.trim(), done: !!i.done })).filter((i) => i.text !== '');
            const pending = $('[data-new-item]', form).value.trim();
            if (pending) list.push({ text: pending, done: false });
            return {
                title: f.title.value, description: f.description.value, product_id: Number(f.product_id.value) || 0,
                column_id: Number(f.column_id.value), kind: f.kind.value, priority: f.priority.value, due: f.due.value,
                release: f.release.value, labels: f.labels.value.split(',').map((l) => l.trim()).filter(Boolean), checklist: list,
            };
        }

        // conflicts: a field changed elsewhere while the dialog was open (409); the typed text stays
        function hideConflicts() {
            $('[data-conflict-note]', dlg).hidden = true;
            $$('[data-conflict]', dlg).forEach((n) => { n.hidden = true; });
        }
        function conflictText(field, v) {
            switch (field) {
                case 'product_id': return v ? st.products.find((p) => p.id === v)?.name || '–' : 'Ohne Produkt';
                case 'column_id': return st.columns.find((c) => c.id === v)?.name || '–';
                case 'kind': return KINDS[v] || v;
                case 'priority': return PRIORITIES[v] || v;
                case 'due': return v ? dateLong.format(parseDay(v)) : 'Kein Datum';
                case 'labels': return v.length ? v.join(', ') : 'Keine';
                case 'checklist': return v.length ? v.map((i) => (i.done ? '☑ ' : '☐ ') + i.text).join(', ') : 'Leer';
                default: return v === '' ? 'Leer' : String(v);
            }
        }
        function showConflicts(conflicts) {
            st.dialog.conflicts = conflicts;
            $('[data-conflict-note]', dlg).hidden = false;
            for (const [field, v] of Object.entries(conflicts)) {
                const n = $('[data-conflict="' + field + '"]', dlg);
                if (!n) continue;
                $('[data-conflict-text]', n).textContent = conflictText(field, v);
                n.hidden = false;
            }
        }
        dlg.addEventListener('click', (e) => {
            const b = e.target.closest('[data-take-theirs]');
            if (!b || !st.dialog?.conflicts) return;
            const field = b.dataset.takeTheirs;
            const v = st.dialog.conflicts[field];
            const f = form.elements;
            if (field === 'labels') f.labels.value = v.join(', ');
            else if (field === 'checklist') { st.dialog.items = v.map((i) => ({ text: i.text, done: !!i.done })); drawItems(); }
            else if (field === 'product_id' || field === 'column_id') { f[field].value = String(v || 0); f[field].dispatchEvent(new CustomEvent('pk-sync')); }
            else { f[field].value = v; f[field].dispatchEvent(new CustomEvent('pk-sync')); }
            delete st.dialog.conflicts[field];
            b.closest('[data-conflict]').hidden = true;
            if (!Object.keys(st.dialog.conflicts).length) $('[data-conflict-note]', dlg).hidden = true;
        });

        form.addEventListener('submit', async (e) => {
            e.preventDefault();
            if (!st.dialog) return;
            clearErrors(form);
            if (!required(form)) return;
            const d = st.dialog;
            await busy(e.submitter, async () => {
                try {
                    if (d.card) {
                        const full = body();
                        const send = { base: {} };
                        for (const f of CARD_FIELDS) {
                            if (sameValue(full[f], d.base[f])) continue;
                            send[f] = full[f];
                            send.base[f] = d.base[f];
                        }
                        if (Object.keys(send.base).length) {
                            const saved = await own(() => api('/api/cards/' + d.card.id, { method: 'PUT', body: send }));
                            replace(saved);
                            if (saved.column_id !== d.card.column_id) await reload(); else render();
                        }
                        toast('success', 'Karte gespeichert.');
                    } else {
                        st.cards.push(await own(() => api('/api/cards', { method: 'POST', body: body() })));
                        render();
                        toast('success', 'Karte hinzugefügt.');
                    }
                    dlg.close();
                } catch (x) {
                    if (x.status === 409 && x.data?.conflicts && x.data?.card) {
                        // keep what was typed; show the other version at each field. A second save keeps
                        // ours for those fields, "Übernehmen" takes theirs.
                        const now = x.data.card;
                        replace(now);
                        render();
                        d.card = now;
                        for (const f of Object.keys(x.data.conflicts)) d.base[f] = snapshot(now)[f];
                        showConflicts({ ...x.data.conflicts });
                        return;
                    }
                    fail(x, form);
                }
            });
        });

        $('[data-delete-card]', dlg).addEventListener('click', async (e) => {
            const d = st.dialog;
            if (!d?.card) return;
            const yes = await ui().confirm({ title: '„' + d.card.title + '“ löschen?', text: 'Die Karte wird endgültig entfernt.', button: 'Löschen' });
            if (!yes) return;
            await busy(e.currentTarget, async () => {
                try {
                    await own(() => api('/api/cards/' + d.card.id, { method: 'DELETE' }));
                    st.cards = st.cards.filter((c) => c.id !== d.card.id);
                    render();
                    delete dlg.dataset.dirty;
                    dlg.close();
                    toast('success', 'Karte gelöscht.');
                } catch (x) { toast('error', x.message); }
            });
        });

        render();
        scheduleLive();
    }

    // ------------------------------------------------------------------ products

    function products(page) {
        const dlg = $('[data-product-dialog]', page);
        if (!dlg || page.dataset.ready) return;
        page.dataset.ready = '1';
        const form = $('[data-product-form]', dlg);
        let editing = 0;
        const open = (b) => {
            editing = b ? Number(b.dataset.editProduct) : 0;
            form.reset();
            clearErrors(form);
            $('[data-product-dialog-title]', dlg).textContent = editing ? 'Produkt bearbeiten' : 'Produkt hinzufügen';
            let color = b?.dataset.color;
            if (!color) { // the first colour no active product has yet
                const used = new Set($$('tr[data-product] .pb-dot', page).map((d) => d.dataset.color));
                color = $$('input[name="color"]', form).map((i) => i.value).find((c) => !used.has(c)) || 'cerulean';
            }
            form.elements.name.value = b?.dataset.name || '';
            form.elements.description.value = b?.dataset.description || '';
            const radio = $('input[name="color"][value="' + CSS.escape(color) + '"]', form);
            if (radio) radio.checked = true;
            delete dlg.dataset.dirty;
            dlg.showModal();
            form.elements.name.focus();
        };
        page.addEventListener('click', async (e) => {
            let b;
            if ((b = e.target.closest('[data-new-product]'))) open(null);
            else if ((b = e.target.closest('[data-edit-product]'))) open(b);
            else if ((b = e.target.closest('[data-archive-product], [data-restore-product]'))) {
                const on = b.hasAttribute('data-archive-product');
                const id = b.dataset.archiveProduct || b.dataset.restoreProduct;
                await busy(b, async () => {
                    try {
                        await api('/api/products/' + id, { method: 'PUT', body: { archived: on } });
                        toast('success', on ? '„' + b.dataset.name + '“ archiviert.' : '„' + b.dataset.name + '“ ist wieder aktiv.');
                        swap();
                    } catch (x) { toast('error', x.message); }
                });
            } else if ((b = e.target.closest('[data-delete-product]'))) {
                const n = Number(b.dataset.open) + Number(b.dataset.done);
                const yes = await ui().confirm({ title: '„' + b.dataset.name + '“ löschen?', button: 'Löschen',
                    text: n ? (n === 1 ? 'Die Karte des Produkts bleibt erhalten, dann ohne Produkt.' : 'Die ' + n + ' Karten des Produkts bleiben erhalten, dann ohne Produkt.') : 'Das Produkt wird entfernt.' });
                if (!yes) return;
                try {
                    await api('/api/products/' + b.dataset.deleteProduct, { method: 'DELETE' });
                    toast('success', '„' + b.dataset.name + '“ gelöscht.');
                    swap();
                } catch (x) { toast('error', x.message); }
            }
        });
        form.addEventListener('submit', async (e) => {
            e.preventDefault();
            clearErrors(form);
            if (!required(form)) return;
            const body = { name: form.elements.name.value, description: form.elements.description.value, color: form.elements.color.value };
            await busy(e.submitter, async () => {
                try {
                    if (editing) await api('/api/products/' + editing, { method: 'PUT', body });
                    else await api('/api/products', { method: 'POST', body });
                    dlg.close();
                    toast('success', editing ? 'Produkt gespeichert.' : 'Produkt hinzugefügt.');
                    swap();
                } catch (x) { fail(x, form); }
            });
        });
    }

    // ------------------------------------------------------------------ columns

    function columns(page) {
        const dlg = $('[data-column-dialog]', page);
        if (!dlg || page.dataset.ready) return;
        page.dataset.ready = '1';
        const form = $('[data-column-form]', dlg);
        let editing = 0;
        const open = (b) => {
            editing = b ? Number(b.dataset.editColumn) : 0;
            form.reset();
            clearErrors(form);
            $('[data-column-dialog-title]', dlg).textContent = editing ? 'Spalte bearbeiten' : 'Spalte hinzufügen';
            form.elements.name.value = b?.dataset.name || '';
            form.elements.wip_limit.value = b?.dataset.wip || '0';
            form.elements.done.checked = b?.dataset.done === 'true';
            form.elements.wip_limit.dispatchEvent(new CustomEvent('pk-sync'));
            delete dlg.dataset.dirty;
            dlg.showModal();
            form.elements.name.focus();
        };
        page.addEventListener('click', async (e) => {
            let b;
            if ((b = e.target.closest('[data-new-column]'))) open(null);
            else if ((b = e.target.closest('[data-edit-column]'))) open(b);
            else if ((b = e.target.closest('[data-move-column]'))) {
                const ids = $$('tr[data-column]', page).map((r) => Number(r.dataset.column));
                const i = Number(b.dataset.moveColumn);
                const j = i + Number(b.dataset.step);
                if (j < 0 || j >= ids.length) return;
                [ids[i], ids[j]] = [ids[j], ids[i]];
                await busy(b, async () => {
                    try {
                        await api('/api/columns/order', { method: 'PUT', body: { ids } });
                        swap();
                    } catch (x) { toast('error', x.message); }
                });
            } else if ((b = e.target.closest('[data-delete-column]'))) {
                const yes = await ui().confirm({ title: 'Spalte „' + b.dataset.name + '“ löschen?', text: 'Die Spalte verschwindet vom Board.', button: 'Löschen' });
                if (!yes) return;
                try {
                    await api('/api/columns/' + b.dataset.deleteColumn, { method: 'DELETE' });
                    toast('success', 'Spalte „' + b.dataset.name + '“ gelöscht.');
                    swap();
                } catch (x) { toast('error', x.message); }
            } else if ((b = e.target.closest('[data-settings-tabs] [role="tab"]'))) {
                history.replaceState(null, '', b.dataset.path);
                document.title = (b.dataset.path === '/settings' ? 'Einstellungen' : 'Aktualisierung') + ' · PK95 PlanBoard';
                const add = $('[data-new-column]', page);
                if (add) add.hidden = b.dataset.path !== '/settings';
            }
        });
        form.addEventListener('submit', async (e) => {
            e.preventDefault();
            clearErrors(form);
            if (!required(form)) return;
            const body = { name: form.elements.name.value, wip_limit: Number(form.elements.wip_limit.value) || 0, done: form.elements.done.checked };
            await busy(e.submitter, async () => {
                try {
                    if (editing) await api('/api/columns/' + editing, { method: 'PUT', body });
                    else await api('/api/columns', { method: 'POST', body });
                    dlg.close();
                    toast('success', editing ? 'Spalte gespeichert.' : 'Spalte hinzugefügt.');
                    swap();
                } catch (x) { fail(x, form); }
            });
        });
    }

    // ------------------------------------------------------------------ Einstellungen → Aktualisierung

    // The server only asks; a helper with root rights installs (internal/selfupdate). While an
    // update runs the page polls, waits through the restart and reloads itself in the new version.
    function updatePanel(box) {
        if (box.dataset.ready) return;
        box.dataset.ready = '1';
        let info = {};
        try { info = JSON.parse($('#pb-update', box).textContent) || {}; } catch { info = {}; }
        let away = false;
        let polling = false;
        const u = (k) => $('[data-u="' + k + '"]', box);
        const running = () => info.phase === 'requested' || info.phase === 'running';
        const setupNeeded = () => info.available && !info.helper && info.source && !info.demo && !running();

        function draw() {
            u('current').textContent = info.current || '–';
            const latest = u('latest-line');
            latest.replaceChildren();
            if (info.latest) {
                latest.append(el('span', 'pk-mono', info.latest), ' ');
                if (!running()) latest.append(info.available ? el('span', 'pk-badge pk-badge--blue', 'Neu') : el('span', 'pk-badge pk-badge--green', 'Aktuell'));
                if (info.released) latest.append(' ', el('span', 'pk-muted pk-small', 'vom ' + when(info.released)));
            } else latest.append(el('span', 'pk-muted', 'noch nicht nachgesehen'));
            u('checked').textContent = info.checked ? when(info.checked) : '–';
            u('error').hidden = !info.error;
            u('error').firstElementChild.textContent = info.error || '';
            u('running').hidden = !running();
            u('running-title').textContent = 'Update auf ' + (info.phase_version || info.latest) + ' läuft. ';
            u('running-step').textContent = away ? 'Der Server startet neu.' : info.phase === 'requested' ? 'Der Update-Helfer beginnt gleich.'
                : { download: 'Die neue Version wird geladen.', verify: 'Signatur und Prüfsumme stimmen, die neue Version wird vorbereitet.', restart: 'Der Server startet neu.' }[info.step] || '';
            const failed = !running() && info.phase === 'failed' && info.phase_version !== info.current;
            u('failed').hidden = !failed;
            u('failed-title').textContent = 'Update auf ' + info.phase_version + ' fehlgeschlagen. ';
            u('failed-text').textContent = (info.phase_error ? info.phase_error + ' ' : '') + (info.restored ? 'Die bisherige Version ' + info.current + ' wurde zurückgeholt und läuft.' : 'Es läuft weiterhin ' + info.current + '.');
            u('notes-box').hidden = !(info.available && info.notes);
            u('notes-title').textContent = 'Neu in ' + info.latest;
            u('notes').textContent = info.notes || '';
            u('setup').hidden = !setupNeeded();
            u('setup-title').textContent = info.container ? 'Im Container aktualisieren' : 'Installation per Klick einrichten';
            u('setup-text').textContent = info.container ? 'Ein Container kann sich nicht selbst austauschen. Im Ordner der compose-Datei ausführen:'
                : 'PK95 PlanBoard darf sein eigenes Programm nicht ändern. Das übernimmt ein Helfer mit Root-Rechten, der nur signierte, neuere Versionen annimmt. Einmalig auf diesem Server als root ausführen, danach die Seite neu laden:';
            u('setup-command').textContent = info.container ? 'docker compose pull && docker compose up -d' : 'sudo pk95planboard update-helper install';
            const install = $('[data-update-install]', box);
            install.hidden = !(info.available && (info.helper || !setupNeeded()));
            install.disabled = !info.can_install || running();
            u('install-label').textContent = 'Version ' + info.latest + ' installieren';
            $('[data-update-check]', box).disabled = running() || !info.source || info.demo;
            const showReason = !running() && info.reason && (!info.source || info.demo || (info.available && info.helper && !info.can_install));
            u('reason').hidden = !showReason;
            u('reason').textContent = info.reason || '';
            u('auto').hidden = !info.source;
            const ac = $('[data-auto-check]', box);
            const ai = $('[data-auto-install]', box);
            ac.setAttribute('aria-checked', String(!!info.auto_check));
            ai.setAttribute('aria-checked', String(!!info.auto_install));
            ac.disabled = !!info.demo || !!info.auto_install;
            ai.disabled = !!info.demo;
            u('auto-install-help').textContent = 'Nachts zwischen ' + (info.window || '3 und 5 Uhr') + ', mit Sicherung der Datenbank vorher. Startet eine neue Version nicht, kommt die bisherige zurück und diese Version wird nicht noch einmal versucht.' + (info.helper ? '' : ' Wirkt erst, wenn der Update-Helfer eingerichtet ist.');
        }

        function poll() {
            if (polling) return;
            polling = true;
            const before = info.current;
            const next = async () => {
                try {
                    const n = await api('/api/update');
                    away = false;
                    if (n.current !== before && n.phase !== 'running') { location.reload(); return; } // the helper still watches for some seconds
                    info = { ...n, current: before };
                    if (n.phase !== 'requested' && n.phase !== 'running') { polling = false; info = n; draw(); return; }
                } catch (e) {
                    if (e.status === 401) { location.reload(); return; }
                    away = true;
                }
                draw();
                setTimeout(next, 2000);
            };
            setTimeout(next, 1000);
        }

        box.addEventListener('click', async (e) => {
            let b;
            if ((b = e.target.closest('[data-update-check]'))) {
                await busy(b, async () => {
                    try {
                        info = await api('/api/update/check', { method: 'POST' });
                        draw();
                        if (info.error) toast('error', info.error);
                        else if (!info.available) toast('success', 'PK95 PlanBoard ist aktuell.');
                    } catch (x) { toast('error', x.message); }
                });
            } else if ((b = e.target.closest('[data-update-install]'))) {
                const yes = await ui().confirm({ title: 'Version ' + info.latest + ' installieren?', button: 'Installieren', tone: 'blue',
                    text: 'PK95 PlanBoard startet dabei neu und ist etwa eine halbe Minute nicht erreichbar. Die Datenbank wird vorher gesichert; startet die neue Version nicht, kommt die bisherige zurück.' });
                if (!yes) return;
                await busy(b, async () => {
                    try {
                        info = await api('/api/update/install', { method: 'POST' });
                        draw();
                        poll();
                    } catch (x) { toast('error', x.message); }
                });
            } else if ((b = e.target.closest('[data-auto-check], [data-auto-install]'))) {
                if (b.disabled) return;
                const key = b.hasAttribute('data-auto-check') ? 'auto_check' : 'auto_install';
                b.disabled = true;
                try {
                    info = await api('/api/update', { method: 'PUT', body: { [key]: !info[key] } });
                    toast('success', 'Gespeichert.');
                } catch (x) { toast('error', x.message); }
                draw(); // the switch shows the stored value
            }
        });

        draw();
        if (running()) poll();
    }

    // ------------------------------------------------------------------ passkeys (passkeys.go)

    const b64 = (s) => Uint8Array.from(atob(s.replace(/-/g, '+').replace(/_/g, '/').padEnd(Math.ceil(s.length / 4) * 4, '=')), (c) => c.charCodeAt(0)).buffer;
    const enc = (buf) => btoa(String.fromCharCode(...new Uint8Array(buf))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=/g, '');
    const webauthn = () => window.isSecureContext && typeof window.PublicKeyCredential === 'function';
    const aborted = (e) => ['NotAllowedError', 'AbortError'].includes(e?.name);

    async function createCredential(o) {
        const c = await navigator.credentials.create({ publicKey: { ...o, challenge: b64(o.challenge), user: { ...o.user, id: b64(o.user.id) },
            excludeCredentials: (o.excludeCredentials || []).map((x) => ({ ...x, id: b64(x.id) })) } });
        return { id: c.id, rawId: enc(c.rawId), type: c.type, authenticatorAttachment: c.authenticatorAttachment || undefined,
            clientExtensionResults: c.getClientExtensionResults(),
            response: { attestationObject: enc(c.response.attestationObject), clientDataJSON: enc(c.response.clientDataJSON),
                transports: c.response.getTransports ? c.response.getTransports() : undefined } };
    }

    async function getCredential(o) {
        const allow = (o.allowCredentials || []).map((x) => ({ ...x, id: b64(x.id) }));
        const c = await navigator.credentials.get({ publicKey: { ...o, challenge: b64(o.challenge), allowCredentials: allow.length ? allow : undefined } });
        return { id: c.id, rawId: enc(c.rawId), type: c.type, authenticatorAttachment: c.authenticatorAttachment || undefined,
            clientExtensionResults: c.getClientExtensionResults(),
            response: { authenticatorData: enc(c.response.authenticatorData), clientDataJSON: enc(c.response.clientDataJSON),
                signature: enc(c.response.signature), userHandle: c.response.userHandle ? enc(c.response.userHandle) : undefined } };
    }

    function explain(e, fallback) {
        if (e?.name === 'InvalidStateError') return 'Auf diesem Gerät gibt es schon einen Passkey für dein Konto.';
        if (e instanceof ApiError) {
            if (e.status === 403 && e.message) return e.message;
            if (e.status === 401 || e.status === 403) return 'Die Sitzung ist abgelaufen. Bitte lade die Seite neu.';
            if (e.status === 429) return 'Zu viele Versuche. Bitte warte einen Moment.';
            if (e.status === 422) return e.message || fallback;
            if (e.status === 0) return e.message;
            return 'Die App hat nicht richtig geantwortet. Bitte versuche es noch einmal.';
        }
        return 'Das hat nicht geklappt. Bitte versuche es noch einmal.';
    }

    function showError(node, text) {
        node.textContent = text;
        node.hidden = !text;
    }

    // the login page: "Mit Passkey anmelden" only when the app offers passkeys
    async function passkeyLogin(box) {
        if (box.dataset.ready || !webauthn()) return;
        box.dataset.ready = '1';
        try { await api('/login/passkey/options'); } catch { return; }
        box.hidden = false;
        const err = $('[data-passkey-error]', box);
        $('[data-passkey-signin]', box).addEventListener('click', (e) => busy(e.currentTarget, async () => {
            showError(err, '');
            try {
                const { options } = await api('/login/passkey/options');
                const credential = await getCredential(options);
                const { redirect } = await api('/login/passkey', { method: 'POST', body: { credential, remember: !!$('#remember_me')?.checked } });
                location.assign(redirect || '/');
            } catch (x) {
                if (!aborted(x)) showError(err, explain(x, 'Dieser Passkey gilt hier nicht (mehr). Melde dich mit deinem Passwort an und lege ihn neu an.'));
            }
        }));
    }

    // the passkeys page: list, add (after the password when the app asks for it), remove
    function passkeyPage(box) {
        if (box.dataset.ready) return;
        box.dataset.ready = '1';
        const list = $('[data-passkey-list]', box);
        const bodyBox = $('[data-passkeys-body]', box);
        const err = $('[data-passkey-error]', box);
        const add = $('[data-passkey-add]', box);
        const confirmForm = $('[data-passkey-confirm]', box);
        const hint = $('[data-passkey-hint]', box);
        let reason = !window.isSecureContext ? 'Passkeys brauchen eine Adresse mit HTTPS. Öffne die App über ihre Domain.'
            : !webauthn() ? 'Dieser Browser unterstützt keine Passkeys.' : '';
        let available = true;
        let pending = null;

        const render = (entries) => {
            $('[data-passkeys-loading]', box).hidden = true;
            list.replaceChildren(...entries.map((p) => {
                const li = el('li');
                li.dataset.passkey = p.id;
                li.innerHTML = icon('key') + '<div><b></b><small></small></div><button type="button" class="pk-iconbtn pk-iconbtn--red" data-pk-tip="Entfernen">' + icon('trash') + '</button>';
                li.querySelector('b').textContent = p.name;
                li.querySelector('small').textContent = [p.authenticator, p.created_at ? 'angelegt ' + when(p.created_at) : '',
                    p.last_used_at ? 'zuletzt benutzt ' + when(p.last_used_at) : 'noch nicht benutzt'].filter(Boolean).join(' · ');
                const button = li.querySelector('button');
                button.setAttribute('aria-label', 'Passkey ' + p.name + ' entfernen');
                button.addEventListener('click', () => remove(p, button));
                return li;
            }));
            list.hidden = entries.length === 0;
            bodyBox.hidden = false;
            $('[data-passkey-empty]', box).hidden = entries.length > 0 || !available || !!reason;
            hint.hidden = !reason;
            hint.firstElementChild.textContent = reason;
            add.hidden = !available || !!reason || !!pending;
        };
        const load = async () => {
            try {
                render(await api('/account/passkeys'));
            } catch (e) {
                if (e instanceof ApiError && e.status === 404) {
                    available = false;
                    reason = e.message || 'Passkeys sind hier nicht eingerichtet: Die App braucht dafür ihre Adresse mit HTTPS (PK95_UI_URL).';
                } else showError(err, explain(e, ''));
                render([]);
            }
        };
        const run = async (fn, button) => busy(button, async () => {
            showError(err, '');
            try {
                const text = await fn();
                await load();
                toast('success', text);
            } catch (e) {
                if (e instanceof ApiError && e.status === 423) {
                    pending = fn;
                    add.hidden = true;
                    confirmForm.hidden = false;
                    confirmForm.elements.password.focus();
                } else if (!aborted(e)) showError(err, explain(e, 'Der Passkey ließ sich nicht anlegen. Bitte versuche es noch einmal.'));
            }
        });
        const remove = async (p, button) => {
            const yes = await ui().confirm({ title: 'Passkey „' + p.name + '“ entfernen?', button: 'Entfernen',
                text: 'Mit „' + p.name + '“ kannst du dich danach nicht mehr anmelden. Den Eintrag auf deinem Gerät löschst du dort selbst.' });
            if (yes) run(async () => { await api('/account/passkeys/' + encodeURIComponent(p.id), { method: 'DELETE' }); return 'Passkey entfernt.'; }, button);
        };
        add.addEventListener('submit', (e) => {
            e.preventDefault();
            const name = add.elements.name.value.trim();
            if (name === '') { showError(err, 'Bitte gib dem Passkey einen Namen.'); return; }
            run(async () => {
                const { options } = await api('/account/passkeys/options');
                const credential = await createCredential(options);
                await api('/account/passkeys', { method: 'POST', body: { name, credential } });
                add.reset();
                return 'Passkey hinzugefügt. Du kannst dich ab jetzt damit anmelden.';
            }, e.submitter);
        });
        const closeConfirm = () => {
            confirmForm.reset();
            confirmForm.hidden = true;
            pending = null;
            add.hidden = !available || !!reason;
        };
        confirmForm.addEventListener('submit', (e) => {
            e.preventDefault();
            busy(e.submitter, async () => {
                showError(err, '');
                try {
                    await api('/account/confirm', { method: 'POST', body: { password: confirmForm.elements.password.value } });
                } catch (x) { showError(err, explain(x, 'Das Passwort ist falsch.')); return; }
                const fn = pending;
                closeConfirm();
                await run(fn, null);
            });
        });
        $('[data-passkey-cancel]', box).addEventListener('click', () => { closeConfirm(); showError(err, ''); });
        load();
    }

    // ------------------------------------------------------------------ start

    document.addEventListener('click', (e) => {
        const b = e.target.closest?.('[data-pb-icons]');
        if (b) iconsStage(!document.documentElement.classList.contains('pb-menu-icons'));
    });

    function startPage() {
        const page = $('[data-page]');
        if (page?.matches('[data-board-page]')) board(page);
        else if (page) { products(page); columns(page); }
        $$('[data-update]').forEach(updatePanel);
        $$('[data-passkey-login]').forEach(passkeyLogin);
        $$('[data-passkeys]').forEach(passkeyPage);
    }

    iconsStage(document.documentElement.classList.contains('pb-menu-icons'));
    startPage();
})();
