/*
 * PK95 PlanBoard: the Alpine components of the pages (board, products, columns, update). Loaded before
 * the kit's pk95.js, which brings Alpine, pk95.api(), pk95.notice() and $store.confirm.
 */
(() => {
    const KINDS = { feature: 'Feature', improvement: 'Verbesserung', bug: 'Fehler', task: 'Aufgabe' };
    const PRIORITIES = { low: 'Niedrig', normal: 'Normal', high: 'Hoch', critical: 'Kritisch' };
    const DAY = 86400000;

    /** The first data the server put into the page (<script id="pb-data">). */
    function pageData() {
        const el = document.getElementById('pb-data');
        try { return el ? JSON.parse(el.textContent) : null; } catch (e) { return null; }
    }

    /** Field errors of a 422 answer, or a toast for anything else. */
    function failed(err, target) {
        if (err.status === 422 && err.data && err.data.fields) {
            Object.assign(target, err.data.fields);
            return;
        }
        pk95.notice('error', err.message);
    }

    function today() {
        const d = new Date();
        return new Date(d.getFullYear(), d.getMonth(), d.getDate());
    }

    function parseDay(s) {
        const [y, m, d] = s.split('-').map(Number);
        return new Date(y, m - 1, d);
    }

    const dateFmt = new Intl.DateTimeFormat('de-DE', { day: '2-digit', month: '2-digit' });
    const dateLong = new Intl.DateTimeFormat('de-DE', { day: 'numeric', month: 'long', year: 'numeric' });
    const stampFmt = new Intl.DateTimeFormat('de-DE', { dateStyle: 'medium', timeStyle: 'short' });

    function chipClass(on) {
        const base = 'inline-flex items-center gap-1.5 rounded-lg border transition-colors px-3 py-1.5 text-sm ';
        return base + (on
            ? 'border-cerulean-600 bg-cerulean-600 text-white'
            : 'border-gray-200 bg-white text-gray-700 hover:bg-gray-100 dark:border-gray-700 dark:bg-gray-800 dark:text-gray-300 dark:hover:bg-gray-700');
    }

    // The fields of a card the dialog edits, in the form the API takes them.
    const CARD_FIELDS = ['title', 'description', 'product_id', 'column_id', 'kind', 'priority', 'due', 'release', 'labels', 'checklist'];

    /** A card's editable fields as the API takes them: the base a save says it started from. */
    function snapshot(card) {
        return {
            title: card.title, description: card.description, product_id: card.product_id || 0,
            column_id: card.column_id, kind: card.kind, priority: card.priority, due: card.due || '',
            release: card.release || '', labels: [...card.labels],
            checklist: card.checklist.map((i) => ({ text: i.text, done: !!i.done })),
        };
    }

    const sameValue = (a, b) => JSON.stringify(a) === JSON.stringify(b);

    const emptyCard = (col, product) => ({
        title: '', description: '', product_id: product, column_id: col, kind: 'feature', priority: 'normal',
        due: '', release: '', labels: '', checklist: [],
    });

    document.addEventListener('alpine:init', () => {
        /*
         * The page frame. On wide screens the sidebar has three stages: offen (icons and labels),
         * symbole (icons only, the label as tooltip) and aus (hidden). The stage lives on <html data-menu>,
         * set before the first paint by the inline script in layout.html; planboard.css draws it.
         * On a phone the sidebar stays the kit's overlay (mobilOffen).
         */
        const STAGES = ['offen', 'symbole', 'aus'];
        const NEXT_TIP = { offen: 'Nur Symbole zeigen', symbole: 'Menü ausblenden', aus: 'Menü einblenden' };
        Alpine.data('planLayout', () => ({
            stufe: STAGES.includes(document.documentElement.dataset.menu) ? document.documentElement.dataset.menu : 'offen',
            mobilOffen: false,
            setze(stufe) {
                this.stufe = stufe;
                document.documentElement.dataset.menu = stufe;
                try { localStorage.setItem('pb-menu', stufe); } catch (e) { /* private mode: only this page */ }
            },
            menuWeiter() {
                this.setze(STAGES[(STAGES.indexOf(this.stufe) + 1) % STAGES.length]);
            },
            menuTip() {
                return NEXT_TIP[this.stufe];
            },
            mobilUmschalten(offen) {
                this.mobilOffen = offen === undefined ? !this.mobilOffen : offen;
                document.body.classList.toggle('overflow-hidden', this.mobilOffen);
            },
        }));

        // ---------------------------------------------------------------- board
        Alpine.data('board', () => ({
            columns: [],
            products: [],
            cards: [],
            filter: { product: 'all', kind: '', q: '' },
            dialog: null, // { id, card, form, errors, newItem }
            quick: { col: null, title: '' },
            drag: null, // { id, col, index, before, after } while a card is dragged
            busy: false,

            init() {
                this.apply(pageData());
                const q = new URLSearchParams(location.search);
                let product = q.get('product');
                if (product === null) {
                    try { product = localStorage.getItem('pk95planboard-product'); } catch (e) { product = null; }
                }
                if (product === 'none' || (product && this.products.some((p) => String(p.id) === product && !p.archived))) {
                    this.filter.product = product;
                }
                this.$watch('filter.product', (v) => {
                    try { localStorage.setItem('pk95planboard-product', v); } catch (e) { /* private mode */ }
                    const url = new URL(location.href);
                    if (v === 'all') url.searchParams.delete('product'); else url.searchParams.set('product', v);
                    history.replaceState(null, '', url);
                });
            },

            apply(data) {
                if (!data) return;
                this.columns = data.columns || [];
                this.products = data.products || [];
                this.cards = data.cards || [];
            },

            async reload() {
                try {
                    this.apply(await pk95.api('/api/board'));
                } catch (err) {
                    pk95.notice('error', err.message);
                }
            },

            // -- lookups and labels
            product(card) {
                return card.product_id ? this.products.find((p) => p.id === card.product_id) || null : null;
            },
            productColor(card) {
                const p = this.product(card);
                return p ? p.color : 'none';
            },
            productName(id) {
                const p = this.products.find((x) => x.id === id);
                return p ? p.name : '';
            },
            activeProducts() {
                return this.products.filter((p) => !p.archived);
            },
            kindLabel: (k) => KINDS[k] || k,
            priorityLabel: (p) => PRIORITIES[p] || p,
            chip: chipClass,
            allLabels() {
                return [...new Set(this.cards.flatMap((c) => c.labels))].sort((a, b) => a.localeCompare(b, 'de'));
            },

            // -- filtering
            matches(card) {
                const p = this.product(card);
                if (p && p.archived && this.filter.product !== String(p.id)) return false;
                if (this.filter.product === 'none' && card.product_id) return false;
                if (!['all', 'none'].includes(this.filter.product) && String(card.product_id) !== this.filter.product) return false;
                if (this.filter.kind && card.kind !== this.filter.kind) return false;
                const q = this.filter.q.trim().toLowerCase();
                if (q) {
                    const hay = [card.title, card.description, card.release, ...card.labels, p ? p.name : '']
                        .join(' ').toLowerCase();
                    if (!q.split(/\s+/).every((w) => hay.includes(w))) return false;
                }
                return true;
            },
            inColumn(colId) {
                return this.cards.filter((c) => c.column_id === colId).sort((a, b) => a.position - b.position || a.id - b.id);
            },
            visible(colId) {
                return this.inColumn(colId).filter((c) => this.matches(c));
            },
            setProduct(v) {
                this.filter.product = v;
            },

            // -- column header
            countLabel(col) {
                const all = this.inColumn(col.id).length;
                const shown = this.visible(col.id).length;
                let s = shown === all ? String(all) : `${shown} / ${all}`;
                if (col.wip_limit) s += ` · max ${col.wip_limit}`;
                return s;
            },
            wipState(col) {
                if (!col.wip_limit) return '';
                const n = this.inColumn(col.id).length;
                if (n > col.wip_limit) return 'pb-count-over';
                if (n === col.wip_limit) return 'pb-count-full';
                return '';
            },
            wipTip(col) {
                const n = this.inColumn(col.id).length;
                if (!col.wip_limit) return n === 1 ? '1 Karte' : `${n} Karten`;
                if (n > col.wip_limit) return `WIP-Limit überschritten: ${n} von höchstens ${col.wip_limit}`;
                return `${n} von höchstens ${col.wip_limit} Karten`;
            },

            // -- card meta
            hasMeta(card) {
                return card.priority !== 'normal' || card.due || card.checklist.length || card.release
                    || card.description || card.labels.length;
            },
            dueDays(card) {
                return Math.round((parseDay(card.due) - today()) / DAY);
            },
            dueLabel(card) {
                if (!card.due) return '';
                const d = this.dueDays(card);
                if (d === 0) return 'heute';
                if (d === 1) return 'morgen';
                if (d === -1) return 'gestern';
                return dateFmt.format(parseDay(card.due));
            },
            dueClass(card, col) {
                if (!card.due || col.done) return 'text-gray-500 dark:text-gray-400';
                const d = this.dueDays(card);
                if (d < 0) return 'font-medium text-red-600 dark:text-red-400';
                if (d <= 3) return 'font-medium text-amber-700 dark:text-amber-300';
                return 'text-gray-500 dark:text-gray-400';
            },
            dueTip(card, col) {
                if (!card.due) return '';
                const s = 'Fällig am ' + dateLong.format(parseDay(card.due));
                const d = this.dueDays(card);
                if (!col.done && d < 0) return `${s} – überfällig seit ${-d} ${-d === 1 ? 'Tag' : 'Tagen'}`;
                return s;
            },
            checkDone(card) {
                return card.checklist.length > 0 && card.checklist.every((i) => i.done);
            },
            checkLabel(card) {
                return `${card.checklist.filter((i) => i.done).length}/${card.checklist.length}`;
            },

            // -- dialog
            quickProduct() {
                const p = this.filter.product;
                return p === 'all' || p === 'none' ? 0 : Number(p);
            },
            newCard(col) {
                const first = col || this.columns.find((c) => !c.done) || this.columns[0];
                if (!first) return;
                this.dialog = { id: 0, card: null, form: emptyCard(first.id, this.quickProduct()), errors: {}, newItem: '' };
            },
            openCard(card) {
                if (this.drag) return;
                this.dialog = {
                    id: card.id,
                    card,
                    form: {
                        title: card.title, description: card.description, product_id: card.product_id,
                        column_id: card.column_id, kind: card.kind, priority: card.priority, due: card.due,
                        release: card.release, labels: card.labels.join(', '),
                        checklist: card.checklist.map((i) => ({ ...i })),
                    },
                    // what this dialog started from: a save sends only the fields changed since, with
                    // their values here, so changes made elsewhere meanwhile (another tab, MCP) survive
                    base: snapshot(card),
                    conflicts: {},
                    errors: {},
                    newItem: '',
                };
            },
            // -- changed elsewhere while the dialog was open (409)
            conflictOf(field) {
                return !!(this.dialog && this.dialog.conflicts && field in this.dialog.conflicts);
            },
            hasConflicts() {
                return !!(this.dialog && this.dialog.conflicts && Object.keys(this.dialog.conflicts).length);
            },
            conflictText(field) {
                if (!this.conflictOf(field)) return '';
                const v = this.dialog.conflicts[field];
                switch (field) {
                    case 'product_id': return v ? this.productName(v) || '–' : 'Ohne Produkt';
                    case 'column_id': return (this.columns.find((c) => c.id === v) || {}).name || '–';
                    case 'kind': return KINDS[v] || v;
                    case 'priority': return PRIORITIES[v] || v;
                    case 'due': return v ? dateLong.format(parseDay(v)) : 'Kein Datum';
                    case 'labels': return v.length ? v.join(', ') : 'Keine';
                    case 'checklist': return v.length ? v.map((i) => (i.done ? '☑ ' : '☐ ') + i.text).join('\n') : 'Leer';
                    default: return v === '' ? 'Leer' : v;
                }
            },
            takeTheirs(field) {
                const d = this.dialog;
                const v = d.conflicts[field];
                if (field === 'labels') d.form.labels = v.join(', ');
                else if (field === 'checklist') d.form.checklist = v.map((i) => ({ ...i }));
                else d.form[field] = v;
                delete d.conflicts[field];
                d.conflicts = { ...d.conflicts };
            },
            closeDialog() {
                this.dialog = null;
            },
            stamps() {
                const c = this.dialog && this.dialog.card;
                if (!c) return '';
                let s = 'Angelegt ' + stampFmt.format(new Date(c.created_at * 1000));
                if (c.updated_at !== c.created_at) s += ' · geändert ' + stampFmt.format(new Date(c.updated_at * 1000));
                if (c.done_at) s += ' · fertig ' + stampFmt.format(new Date(c.done_at * 1000));
                return s;
            },
            addItem() {
                const text = (this.dialog.newItem || '').trim();
                if (!text) return;
                this.dialog.form.checklist.push({ text, done: false });
                this.dialog.newItem = '';
            },
            body(form) {
                const items = form.checklist.filter((i) => i.text.trim() !== '');
                const pending = (this.dialog.newItem || '').trim();
                if (pending) items.push({ text: pending, done: false });
                return {
                    ...form,
                    product_id: Number(form.product_id) || 0,
                    column_id: Number(form.column_id),
                    labels: form.labels.split(',').map((l) => l.trim()).filter(Boolean),
                    checklist: items,
                };
            },
            async saveCard() {
                if (this.busy || !this.dialog) return;
                this.busy = true;
                const d = this.dialog;
                d.errors = {};
                try {
                    if (d.id) {
                        const full = this.body(d.form);
                        const body = { base: {} };
                        for (const f of CARD_FIELDS) {
                            if (sameValue(full[f], d.base[f])) continue;
                            body[f] = full[f];
                            body.base[f] = d.base[f];
                        }
                        if (Object.keys(body.base).length) {
                            const saved = await pk95.api(`/api/cards/${d.id}`, { method: 'PUT', body });
                            this.replace(saved);
                            if (saved.column_id !== d.card.column_id) await this.reload();
                        }
                        pk95.notice('success', 'Karte gespeichert.');
                    } else {
                        this.cards.push(await pk95.api('/api/cards', { method: 'POST', body: this.body(d.form) }));
                        pk95.notice('success', 'Karte angelegt.');
                    }
                    this.dialog = null;
                } catch (err) {
                    if (err.status === 409 && err.data && err.data.conflicts && err.data.card) {
                        // keep what was typed; show the other version at each field. A second save keeps
                        // ours for those fields, "Übernehmen" takes theirs.
                        const now = err.data.card;
                        this.replace(now);
                        d.card = now;
                        for (const f of Object.keys(err.data.conflicts)) d.base[f] = snapshot(now)[f];
                        d.conflicts = { ...err.data.conflicts };
                        return;
                    }
                    failed(err, d.errors);
                } finally {
                    this.busy = false;
                }
            },
            deleteCard() {
                const d = this.dialog;
                if (!d || !d.id) return;
                this.$store.confirm.ask({
                    title: `„${d.card.title}“ löschen?`,
                    text: 'Die Karte wird endgültig entfernt.',
                    button: 'Löschen',
                    ok: async () => {
                        try {
                            await pk95.api(`/api/cards/${d.id}`, { method: 'DELETE' });
                            this.cards = this.cards.filter((c) => c.id !== d.id);
                            this.dialog = null;
                            pk95.notice('success', 'Karte gelöscht.');
                        } catch (err) {
                            pk95.notice('error', err.message);
                        }
                    },
                });
            },
            replace(card) {
                const i = this.cards.findIndex((c) => c.id === card.id);
                if (i >= 0) this.cards.splice(i, 1, card); else this.cards.push(card);
            },

            // -- quick add
            startQuick(col) {
                this.quick = { col: col.id, title: '' };
            },
            async saveQuick(col) {
                const title = this.quick.title.trim();
                if (!title || this.busy) return;
                this.busy = true;
                try {
                    const card = await pk95.api('/api/cards', {
                        method: 'POST',
                        body: { ...emptyCard(col.id, this.quickProduct()), labels: [], title },
                    });
                    this.cards.push(card);
                    this.quick.title = '';
                } catch (err) {
                    pk95.notice('error', err.message);
                } finally {
                    this.busy = false;
                }
            },

            // -- moving
            /** Puts card into column colId before card beforeId (null: at the end); local first. */
            async moveTo(card, colId, beforeId) {
                const from = card.column_id;
                const target = this.inColumn(colId).filter((c) => c.id !== card.id);
                let index = beforeId ? target.findIndex((c) => c.id === beforeId) : target.length;
                if (index < 0) index = target.length;
                if (from === colId && this.inColumn(colId).findIndex((c) => c.id === card.id) === index) return;
                target.splice(index, 0, card);
                card.column_id = colId;
                target.forEach((c, i) => { c.position = i; });
                if (from !== colId) this.inColumn(from).forEach((c, i) => { c.position = i; });
                try {
                    this.replace(await pk95.api(`/api/cards/${card.id}/move`, { method: 'POST', body: { column_id: colId, index } }));
                    const col = this.columns.find((c) => c.id === colId);
                    if (from !== colId && col && col.wip_limit && this.inColumn(colId).length > col.wip_limit) {
                        pk95.notice('error', `„${col.name}“ hat jetzt mehr Karten als das WIP-Limit (${col.wip_limit}).`);
                    }
                } catch (err) {
                    pk95.notice('error', err.message);
                    await this.reload();
                }
            },
            /** Keyboard: Shift + arrow moves a card one column left or right, on top. */
            async shift(card, step) {
                const i = this.columns.findIndex((c) => c.id === card.column_id);
                const next = this.columns[i + step];
                if (!next) return;
                const first = this.inColumn(next.id)[0];
                await this.moveTo(card, next.id, first ? first.id : null);
                this.$nextTick(() => document.querySelector(`[data-card-id="${card.id}"]`)?.focus());
            },
            dragStart(ev, card) {
                this.quick.col = null;
                ev.dataTransfer.effectAllowed = 'move';
                ev.dataTransfer.setData('text/plain', String(card.id));
                // a frame later, so the browser takes its drag image from the card as it is
                requestAnimationFrame(() => { this.drag = { id: card.id, col: null, index: -1, before: null, after: null }; });
            },
            dragEnd() {
                setTimeout(() => { this.drag = null; }, 0);
            },
            dragOver(ev, col) {
                if (!this.drag) return;
                ev.dataTransfer.dropEffect = 'move';
                const els = [...ev.currentTarget.querySelectorAll('[data-card]')]
                    .filter((el) => Number(el.dataset.cardId) !== this.drag.id);
                let index = els.length;
                for (let i = 0; i < els.length; i++) {
                    const r = els[i].getBoundingClientRect();
                    if (ev.clientY < r.top + r.height / 2) { index = i; break; }
                }
                // index counts the visible cards without the dragged one; the placeholder goes
                // before that card in the visible list (which still holds the dragged card)
                const vis = this.visible(col.id);
                const without = vis.filter((c) => c.id !== this.drag.id);
                const before = without[index] || null;
                this.drag.col = col.id;
                this.drag.index = before ? vis.findIndex((c) => c.id === before.id) : vis.length;
                this.drag.before = before ? before.id : null;
                this.drag.after = !before && without.length ? without[without.length - 1].id : null;
            },
            dragLeave(ev, col) {
                if (this.drag && this.drag.col === col.id && !ev.currentTarget.contains(ev.relatedTarget)) {
                    this.drag.col = null;
                }
            },
            placeholderAt(colId, i) {
                return !!this.drag && this.drag.col === colId && this.drag.index === i;
            },
            drop(col) {
                const d = this.drag;
                this.drag = null;
                if (!d || d.col !== col.id) return;
                const card = this.cards.find((c) => c.id === d.id);
                if (!card) return;
                // dropped below the last visible card: right after it in the whole column (a
                // filter may hide cards in between)
                let before = d.before;
                if (!before && d.after) {
                    const all = this.inColumn(col.id).filter((c) => c.id !== card.id);
                    const k = all.findIndex((c) => c.id === d.after);
                    before = all[k + 1] ? all[k + 1].id : null;
                }
                this.moveTo(card, col.id, before);
            },
        }));

        // ---------------------------------------------------------------- products
        Alpine.data('products', () => ({
            list: [],
            unassigned: { open: 0, done: 0 },
            dialog: null,
            form: {},
            busy: false,

            init() {
                const d = pageData() || {};
                this.list = d.products || [];
                this.unassigned = d.unassigned || { open: 0, done: 0 };
            },
            async reload() {
                try {
                    const d = await pk95.api('/api/products');
                    this.list = d.products;
                    this.unassigned = d.unassigned;
                } catch (err) {
                    pk95.notice('error', err.message);
                }
            },
            active() { return this.list.filter((p) => !p.archived); },
            archived() { return this.list.filter((p) => p.archived); },
            percent(p) {
                const all = p.open + p.done;
                return all ? Math.round((p.done / all) * 100) : 0;
            },
            open(p) {
                this.form = p
                    ? { name: p.name, description: p.description, color: p.color, archived: p.archived }
                    : { name: '', description: '', color: 'cerulean', archived: false };
                this.dialog = { id: p ? p.id : 0, errors: {} };
            },
            async save() {
                if (this.busy || !this.dialog) return;
                this.busy = true;
                const d = this.dialog;
                d.errors = {};
                try {
                    if (d.id) await pk95.api(`/api/products/${d.id}`, { method: 'PUT', body: this.form });
                    else await pk95.api('/api/products', { method: 'POST', body: this.form });
                    this.dialog = null;
                    pk95.notice('success', d.id ? 'Produkt gespeichert.' : 'Produkt angelegt.');
                    await this.reload();
                } catch (err) {
                    failed(err, d.errors);
                } finally {
                    this.busy = false;
                }
            },
            async archive(p, on) {
                try {
                    await pk95.api(`/api/products/${p.id}`, { method: 'PUT', body: { archived: on } });
                    pk95.notice('success', on ? `„${p.name}“ archiviert.` : `„${p.name}“ ist wieder aktiv.`);
                    await this.reload();
                } catch (err) {
                    pk95.notice('error', err.message);
                }
            },
            remove(p) {
                const n = p.open + p.done;
                this.$store.confirm.ask({
                    title: `„${p.name}“ löschen?`,
                    text: n ? `${n === 1 ? 'Die Karte' : `Die ${n} Karten`} des Produkts ${n === 1 ? 'bleibt' : 'bleiben'} erhalten, dann ohne Produkt.` : 'Das Produkt wird entfernt.',
                    button: 'Löschen',
                    ok: async () => {
                        try {
                            await pk95.api(`/api/products/${p.id}`, { method: 'DELETE' });
                            pk95.notice('success', 'Produkt gelöscht.');
                            await this.reload();
                        } catch (err) {
                            pk95.notice('error', err.message);
                        }
                    },
                });
            },
        }));

        // ---------------------------------------------------------------- columns
        Alpine.data('columns', () => ({
            list: [],
            cards: [],
            dialog: null,
            form: {},
            busy: false,

            init() {
                const d = pageData() || {};
                this.list = d.columns || [];
                this.cards = d.cards || [];
            },
            async reload() {
                try {
                    const d = await pk95.api('/api/board');
                    this.list = d.columns;
                    this.cards = d.cards;
                } catch (err) {
                    pk95.notice('error', err.message);
                }
            },
            count(c) {
                return this.cards.filter((x) => x.column_id === c.id).length;
            },
            open(c) {
                this.form = c ? { name: c.name, wip_limit: c.wip_limit, done: c.done } : { name: '', wip_limit: 0, done: false };
                this.dialog = { id: c ? c.id : 0, errors: {} };
            },
            async save() {
                if (this.busy || !this.dialog) return;
                this.busy = true;
                const d = this.dialog;
                d.errors = {};
                const body = { ...this.form, wip_limit: Number(this.form.wip_limit) || 0 };
                try {
                    if (d.id) await pk95.api(`/api/columns/${d.id}`, { method: 'PUT', body });
                    else await pk95.api('/api/columns', { method: 'POST', body });
                    this.dialog = null;
                    pk95.notice('success', d.id ? 'Spalte gespeichert.' : 'Spalte angelegt.');
                    await this.reload();
                } catch (err) {
                    failed(err, d.errors);
                } finally {
                    this.busy = false;
                }
            },
            async move(i, step) {
                const ids = this.list.map((c) => c.id);
                const j = i + step;
                if (j < 0 || j >= ids.length) return;
                [ids[i], ids[j]] = [ids[j], ids[i]];
                this.busy = true;
                try {
                    this.list = await pk95.api('/api/columns/order', { method: 'PUT', body: { ids } });
                } catch (err) {
                    pk95.notice('error', err.message);
                } finally {
                    this.busy = false;
                }
            },
            remove(c) {
                this.$store.confirm.ask({
                    title: `Spalte „${c.name}“ löschen?`,
                    text: 'Die Spalte verschwindet vom Board.',
                    button: 'Löschen',
                    ok: async () => {
                        try {
                            await pk95.api(`/api/columns/${c.id}`, { method: 'DELETE' });
                            pk95.notice('success', 'Spalte gelöscht.');
                            await this.reload();
                        } catch (err) {
                            pk95.notice('error', err.message);
                        }
                    },
                });
            },
        }));
        // Einstellungen → Aktualisierung. The server only asks; a helper with root rights
        // installs (internal/selfupdate). While an update runs the page polls, waits through the
        // restart and reloads itself in the new version.
        Alpine.data('updatePage', () => ({
            info: pageData() || {},
            working: false,
            away: false,
            polling: false,

            init() {
                if (this.busy) this.poll();
            },
            get busy() {
                return this.info.phase === 'requested' || this.info.phase === 'running';
            },
            when(t) {
                return stampFmt.format(new Date(t * 1000));
            },
            stepText() {
                if (this.away) return 'Der Server startet neu.';
                if (this.info.phase === 'requested') return 'Der Update-Helfer beginnt gleich.';
                return {
                    download: 'Die neue Version wird geladen.',
                    verify: 'Signatur und Prüfsumme stimmen, die neue Version wird vorbereitet.',
                    restart: 'Der Server startet neu.',
                }[this.info.step] || '';
            },
            setupNeeded() {
                const i = this.info;
                return i.available && !i.helper && i.source && !i.demo && !this.busy;
            },
            setupCommand() {
                return this.info.container ? 'docker compose pull && docker compose up -d' : 'sudo pk95planboard update-helper install';
            },
            async check() {
                this.working = true;
                try {
                    this.info = await pk95.api('/api/update/check', { method: 'POST' });
                    if (this.info.error) pk95.notice('error', this.info.error);
                    else if (!this.info.available) pk95.notice('success', 'PK95 PlanBoard ist aktuell.');
                } catch (err) {
                    pk95.notice('error', err.message);
                } finally {
                    this.working = false;
                }
            },
            async save(body) {
                try {
                    this.info = await pk95.api('/api/update', { method: 'PUT', body });
                    pk95.notice('success', 'Gespeichert.');
                } catch (err) {
                    pk95.notice('error', err.message);
                    this.info = { ...this.info }; // the checkbox shows the stored value again
                }
            },
            install() {
                this.$store.confirm.ask({
                    title: `Version ${this.info.latest} installieren?`,
                    text: 'PK95 PlanBoard startet dabei neu und ist etwa eine halbe Minute nicht erreichbar. Die Datenbank wird vorher gesichert; startet die neue Version nicht, kommt die bisherige zurück.',
                    button: 'Installieren',
                    tone: 'blue',
                    ok: async () => {
                        this.working = true;
                        try {
                            this.info = await pk95.api('/api/update/install', { method: 'POST' });
                            this.poll();
                        } catch (err) {
                            pk95.notice('error', err.message);
                        } finally {
                            this.working = false;
                        }
                    },
                });
            },
            poll() {
                if (this.polling) return;
                this.polling = true;
                const before = this.info.current;
                const next = async () => {
                    try {
                        const n = await pk95.api('/api/update');
                        this.away = false;
                        // the helper still watches the new version for some seconds
                        if (n.current !== before && n.phase !== 'running') {
                            location.reload();
                            return;
                        }
                        this.info = { ...n, current: before };
                        if (n.phase !== 'requested' && n.phase !== 'running') {
                            this.polling = false;
                            this.info = n;
                            return;
                        }
                    } catch (err) {
                        if (err.status === 401) {
                            location.reload();
                            return;
                        }
                        this.away = true;
                    }
                    setTimeout(next, 2000);
                };
                setTimeout(next, 1000);
            },
        }));
    });
})();
