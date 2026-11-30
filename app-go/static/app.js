// tmock UI script (spec §10.1, §10.2).
//
// Loaded with `defer` after htmx and hx-alpine-compat, and before Alpine, so the
// components below are registered before Alpine starts. Alpine is the CSP build:
// components are registered here with Alpine.data(), and the HTML refers to them only by
// name and to their properties and methods by simple reference.
//
// htmx configuration is NOT set here: htmx 4 reads <meta name="htmx-config"> while its
// script loads, which is too early for this file. See internal/views/layout.
//
// This file sets no classes: components own their class names (spec §10.7). State that
// CSS needs is exposed as data attributes (data-type on a toast).

const TOAST_TIMEOUT_MS = 5000;

document.addEventListener('alpine:init', () => {
  // ── Toasts ────────────────────────────────────────────────────────────────
  // Handlers raise them with HX-Trigger: {"toast":{"type","title","message"}}; htmx 4
  // dispatches a "toast" event whose detail is that object (internal/web toast()).
  let nextToastID = 1;
  Alpine.store('toasts', {
    items: [],
    // A toast stays while the pointer is on it or it has focus, and gets the rest of its
    // time back afterwards, so it cannot vanish while it is being read (I16).
    add({ type = 'info', title = '', message = '' } = {}) {
      const id = nextToastID++;
      const dismiss = () => this.remove(id);
      let remaining = TOAST_TIMEOUT_MS;
      let started = Date.now();
      let timer = setTimeout(dismiss, remaining);
      // Hover and focus hold the toast independently: leaving one must not restart the
      // timer while the other still holds it.
      const holds = { hover: false, focus: false };
      const hold = (kind, on) => {
        holds[kind] = on;
        if (holds.hover || holds.focus) {
          if (timer === null) return;
          clearTimeout(timer);
          timer = null;
          remaining -= Date.now() - started;
        } else if (timer === null) {
          started = Date.now();
          timer = setTimeout(dismiss, Math.max(remaining, 1000));
        }
      };
      this.items.push({
        id, type: String(type), title: String(title), message: String(message), dismiss,
        hoverIn: () => hold('hover', true),
        hoverOut: () => hold('hover', false),
        focusIn: () => hold('focus', true),
        // Focus moving to another element of the same toast does not release it.
        focusOut: (e) => { if (!e.currentTarget.contains(e.relatedTarget)) hold('focus', false); },
      });
    },
    remove(id) {
      this.items = this.items.filter((t) => t.id !== id);
    },
  });

  // The toast region (components.ToastRegion) renders the store.
  Alpine.data('toasts', () => ({
    get items() {
      return Alpine.store('toasts').items;
    },
  }));

  document.addEventListener('toast', (e) => Alpine.store('toasts').add(e.detail));

  // A network failure or a timeout: there is no response, so no toast from the server.
  document.addEventListener('htmx:error', () => {
    Alpine.store('toasts').add({
      type: 'error',
      title: 'Connection problem',
      message: 'The server could not be reached. Please try again.',
    });
  });

  // ── Focus after swaps (I16) ───────────────────────────────────────────────
  // A swap that replaces the focused element (a switch in a table, a chip's ✕, a button
  // of the condition builder) would drop keyboard focus to <body>, and a keyboard user
  // would start again at the top of the page. Before each swap the focused element is
  // described; once the new content has settled, and a dialog it opens is open, focus
  // goes to: an element the server marked data-autofocus; else the element with the same
  // id, or the same hx-* URL, name and value; else the element at the same position in
  // the nearest ancestor with an id that is still there. Focus that is still somewhere
  // (a dialog that opened) is left alone.
  const FOCUSABLE = 'a[href], button:not([disabled]), input:not([disabled]):not([type="hidden"]), '
    + 'select:not([disabled]), textarea:not([disabled]), summary, [tabindex]:not([tabindex="-1"])';
  const HX_URLS = ['hx-post', 'hx-get', 'hx-delete', 'hx-put', 'hx-patch'];
  // The request an element makes, method included: Regenerate (hx-post …/token) and
  // Revoke (hx-delete …/token) share a URL.
  const hxRequest = (el) => {
    const attr = HX_URLS.find((a) => el.hasAttribute(a));
    return attr ? `${attr} ${el.getAttribute(attr)}` : null;
  };
  const focusables = (root) => [...root.querySelectorAll(FOCUSABLE)].filter((el) => el.getClientRects().length > 0);
  const describe = (el) => {
    if (!el || el === document.body || !el.isConnected) return null;
    const box = el.parentElement?.closest('[id]');
    return {
      tag: el.tagName,
      id: el.id,
      url: hxRequest(el),
      name: el.getAttribute('name'),
      value: el.getAttribute('value'),
      box: box?.id ?? '',
      index: box ? focusables(box).indexOf(el) : -1,
    };
  };
  const counterpart = (d) => {
    if (d.id) {
      const el = document.getElementById(d.id);
      if (el?.tagName === d.tag) return el;
    }
    if (d.url || d.name) {
      const same = [...document.getElementsByTagName(d.tag)].find((el) => el.getClientRects().length > 0
        && hxRequest(el) === d.url
        && el.getAttribute('name') === d.name && el.getAttribute('value') === d.value);
      if (same) return same;
    }
    const box = d.box && document.getElementById(d.box);
    if (box && d.index >= 0) {
      const list = focusables(box);
      return list[Math.min(d.index, list.length - 1)] ?? null;
    }
    return null;
  };
  // Per request: htmx 4 passes the request's ctx to before:swap and to after:swap, which
  // fires once per request after its content has settled (and a dialog it opens has
  // opened). Overlapping requests keep their own record; a request that swaps nothing
  // never reaches after:swap, and its record goes with its ctx.
  const focusBefore = new WeakMap();
  document.addEventListener('htmx:before:swap', (e) => {
    if (e.detail?.ctx) focusBefore.set(e.detail.ctx, describe(document.activeElement));
  });
  document.addEventListener('htmx:after:swap', (e) => {
    const d = e.detail?.ctx ? focusBefore.get(e.detail.ctx) : null;
    // A task later, so that this runs after anything else that moves the focus on swap.
    setTimeout(() => {
      const marked = document.querySelector('[data-autofocus]');
      if (marked) {
        marked.removeAttribute('data-autofocus');
        marked.focus();
        return;
      }
      const active = document.activeElement;
      if (!d || (active && active !== document.body && active.isConnected)) return;
      counterpart(d)?.focus();
    });
  });

  // ── One request per form at a time (I16) ────────────────────────────────────
  // A busy submit button takes no clicks (app.css), but Enter in a field submits again.
  // While a form's request is in flight (htmx 4 puts htmx-request on it), a further
  // submit is stopped here, in the capture phase, before htmx sees it.
  document.addEventListener('submit', (e) => {
    if (e.target.classList?.contains('htmx-request')) {
      e.preventDefault();
      e.stopImmediatePropagation();
    }
  }, true);

  // ── Modal host (components.ModalHost) ─────────────────────────────────────
  // htmx loads content into #modal-body; the dialog opens when it arrives and is emptied
  // when it closes. Content with data-persistent (an editor with unsaved changes) does not
  // close on a click on the backdrop. A response can close the dialog with
  // HX-Trigger: {"modal:close":{"target":"body"}}, and its Close button with close().
  Alpine.data('modal', () => ({
    init() {
      const dialog = this.$el;
      document.addEventListener('htmx:after:settle', (e) => {
        if (dialog.contains(e.target) && !dialog.open && dialog.querySelector('#modal-body').hasChildNodes()) {
          dialog.showModal();
          // "Show Headers" / "Show Body" open the scenario editor scrolled to that part.
          const id = dialog.querySelector('[data-scroll-to]')?.dataset.scrollTo;
          if (id) document.getElementById(id)?.scrollIntoView({ block: 'start' });
        }
      });
      document.addEventListener('modal:close', () => dialog.close());
      dialog.addEventListener('click', (e) => {
        if (e.target === dialog && !dialog.querySelector('[data-persistent]')) {
          dialog.close();
        }
      });
      dialog.addEventListener('close', () => {
        dialog.querySelector('#modal-body').replaceChildren();
      });
    },
    // The Close button of modal content (components.CloseModalButton). In an x-on
    // handler $el is the button that was clicked, and $root the nearest component, which
    // is the form when the form has one of its own (requiredFields): close the dialog
    // the button is in.
    close() {
      this.$el.closest('dialog')?.close();
    },
  }));

  // ── Confirmation dialog (components.ConfirmDialog) ────────────────────────
  // Replaces window.confirm for hx-confirm: htmx 4 waits for issueRequest() or
  // dropRequest() when the htmx:confirm event is cancelled. Other components ask with
  // a "confirm:ask" event on document, detail {question, accept}; accept() runs on
  // Confirm.
  Alpine.data('confirm', () => ({
    message: '',
    pending: null,
    init() {
      const ask = (question, pending) => {
        this.pending?.dropRequest();
        this.pending = pending;
        this.message = question;
        this.$el.showModal();
      };
      document.addEventListener('htmx:confirm', (e) => {
        const question = e.detail.ctx.confirm;
        if (!question) return;
        e.preventDefault();
        ask(question, e.detail);
      });
      document.addEventListener('confirm:ask', (e) => {
        ask(e.detail.question, { issueRequest: e.detail.accept, dropRequest() {} });
      });
      this.$el.addEventListener('close', () => {
        this.pending?.dropRequest(); // Escape or Cancel
        this.pending = null;
      });
    },
    // $root, not $el: in an x-on handler $el is the button that was clicked.
    accept() {
      const pending = this.pending;
      this.pending = null;
      this.$root.close();
      pending?.issueRequest();
    },
    cancel() {
      this.$root.close();
    },
  }));

  // ── Forms ─────────────────────────────────────────────────────────────────
  // Keeps the submit button disabled while a required field is empty (spec §10.3 Login,
  // A2). Use: x-data="requiredFields" x-on:input="update" on the form, and
  // x-bind:disabled="incomplete" on the button. Without JavaScript the button stays
  // enabled and the server validates.
  Alpine.data('requiredFields', () => ({
    incomplete: false,
    init() {
      this.update();
    },
    update() {
      this.incomplete = [...this.$root.querySelectorAll('[required]')].some((el) => el.value.trim() === '');
    },
  }));

  // ── Popover (components.Popover) ──────────────────────────────────────────
  // Shows the panel beside its trigger while it is hovered or focused. The panel is a
  // native popover in the top layer, placed with fixed coordinates (CSSOM, which the
  // CSP allows), on the right of the trigger or, without room, on its left.
  Alpine.data('popover', () => ({
    show() {
      const panel = this.$root.querySelector('[popover]');
      if (!panel || panel.matches(':popover-open')) return;
      panel.showPopover();
      const gap = 8;
      const anchor = this.$root.getBoundingClientRect();
      const box = panel.getBoundingClientRect();
      let left = anchor.right + gap;
      if (left + box.width > window.innerWidth - gap) left = Math.max(gap, anchor.left - box.width - gap);
      const top = Math.max(gap, Math.min(anchor.top, window.innerHeight - box.height - gap));
      panel.style.left = `${left}px`;
      panel.style.top = `${top}px`;
    },
    hide() {
      const panel = this.$root.querySelector('[popover]');
      if (panel?.matches(':popover-open')) panel.hidePopover();
    },
    // Escape hides an open panel (WCAG 1.4.13), also one opened by hovering while the
    // focus is elsewhere, and only that: a dialog around it stays open.
    dismiss(e) {
      const panel = this.$root.querySelector('[popover]');
      if (!panel?.matches(':popover-open')) return;
      e.preventDefault();
      e.stopPropagation();
      panel.hidePopover();
    },
  }));

  // ── Menu (components.Menu) ────────────────────────────────────────────────
  // A native <details> disclosure. Escape closes an open menu and gives the focus back
  // to its button, without closing a dialog around it.
  Alpine.data('menu', () => ({
    dismiss(e) {
      if (!this.$root.open) return;
      e.preventDefault();
      e.stopPropagation();
      this.$root.open = false;
      this.$root.querySelector('summary')?.focus();
    },
  }));

  // ── Header rows (components.HeaderRows) ───────────────────────────────────
  // Adds a row copied from the blank template, and removes the row whose ✕ was clicked.
  // "header-rows:clear" removes every row; "header-rows:ensure" adds one if there is
  // none. Changes are announced with an input event, as if the user had typed.
  Alpine.data('headerRows', () => ({
    init() {
      this.$root.addEventListener('header-rows:clear', () => {
        this.list().replaceChildren();
        this.changed();
      });
      this.$root.addEventListener('header-rows:ensure', () => {
        if (!this.list().querySelector('[data-header-row]')) this.append(false);
      });
    },
    list() {
      return this.$root.querySelector('[data-header-rows]');
    },
    append(focus) {
      const row = this.$root.querySelector('[data-header-row-template]').content.firstElementChild.cloneNode(true);
      this.list().append(row);
      if (focus) row.querySelector('input')?.focus();
      this.changed();
    },
    add() {
      this.append(true);
    },
    // $el is the ✕ button that was clicked. $root is looked up from $el, so it is read
    // before the row (and the button with it) leaves the document.
    // The focus goes to the next row, or the previous one, or "Add header", so that it is
    // not lost with the row (I16).
    remove() {
      const root = this.$root;
      const row = this.$el.closest('[data-header-row]');
      const next = (row.nextElementSibling ?? row.previousElementSibling)?.querySelector('input')
        ?? root.querySelector('[data-header-add]');
      row.remove();
      next?.focus();
      this.changed(root);
    },
    changed(root = this.$root) {
      root.dispatchEvent(new Event('input', { bubbles: true }));
    },
  }));

  // ── Code textarea (components.CodeTextarea, spec §10.4) ───────────────────
  // Tab inserts two spaces (Shift+Tab still moves the focus back); "Format JSON"
  // pretty-prints the content or says why it is not JSON. The language comes from
  // data-language and changes with a "code-editor:language" event.
  Alpine.data('codeEditor', () => ({
    language: 'Plain text',
    formatError: '',
    // Tab inserts two spaces until Ctrl+M switches it to moving the focus (and back), so
    // that a keyboard user can always leave the field forwards too (WCAG 2.1.2, I16).
    tabInserts: true,
    get keysHint() {
      return this.tabInserts
        ? 'Tab inserts two spaces. Press Ctrl+M to make Tab move to the next field.'
        : 'Tab moves to the next field. Press Ctrl+M to make Tab insert spaces.';
    },
    toggleTab(e) {
      e.preventDefault();
      this.tabInserts = !this.tabInserts;
    },
    init() {
      this.language = this.$root.dataset.language || 'Plain text';
      this.$root.addEventListener('code-editor:language', (e) => {
        this.language = e.detail.language;
        this.formatError = '';
      });
    },
    get notJSON() {
      return this.language !== 'JSON';
    },
    textarea() {
      return this.$root.querySelector('textarea');
    },
    indent(e) {
      if (!this.tabInserts || e.shiftKey || e.altKey || e.ctrlKey || e.metaKey) return;
      e.preventDefault();
      const ta = e.target;
      ta.setRangeText('  ', ta.selectionStart, ta.selectionEnd, 'end');
      ta.dispatchEvent(new Event('input', { bubbles: true }));
    },
    format() {
      const ta = this.textarea();
      try {
        ta.value = JSON.stringify(JSON.parse(ta.value), null, 2);
        this.formatError = '';
        ta.dispatchEvent(new Event('input', { bubbles: true }));
      } catch (err) {
        this.formatError = `Not valid JSON: ${err.message}`;
      }
    },
  }));

  // ── Unsaved changes guard ──────────────────────────────────────────────────
  // On an editor's <form> in the modal (pages.ConditionBuilder, and the scenario editor
  // below): asks before the modal closes with unsaved changes, on Close (the modal's
  // Close button calls the nearest component's close(), which is this one) and on
  // Escape. A form the server marks data-unsaved (a failed save, a builder edit) is
  // unsaved from the start, since what it shows is not what is stored.
  const UNSAVED_QUESTION = 'You will lose unsaved changes. Are you sure you want to close?';
  const unsavedGuard = () => ({
    snapshot: '',
    unsaved: false,
    dialog: null,
    onCancel: null,
    init() {
      this.snapshot = this.serialize();
      this.unsaved = this.$root.hasAttribute('data-unsaved');
      this.dialog = this.$root.closest('dialog');
      this.onCancel = (e) => {
        if (this.dirty()) {
          e.preventDefault();
          this.askToClose();
        }
      };
      this.dialog?.addEventListener('cancel', this.onCancel);
    },
    destroy() {
      this.dialog?.removeEventListener('cancel', this.onCancel);
    },
    serialize() {
      return new URLSearchParams(new FormData(this.$root)).toString();
    },
    dirty() {
      return this.unsaved || this.serialize() !== this.snapshot;
    },
    close() {
      if (this.dirty()) {
        this.askToClose();
        return;
      }
      this.dialog?.close();
    },
    askToClose() {
      const dialog = this.dialog;
      document.dispatchEvent(new CustomEvent('confirm:ask', {
        detail: { question: UNSAVED_QUESTION, accept: () => dialog?.close() },
      }));
    },
  });
  Alpine.data('unsavedGuard', unsavedGuard);

  // ── Scenario editor (pages.ScenarioForm, spec §10.3 SC3–SC4) ──────────────
  // On the editor's <form>. Keeps the body's language hint in step with the
  // Content-Type header row (the same rule as pages.BodyLanguage), clears the header
  // rows when their switch goes off, and asks before closing with unsaved changes
  // (unsavedGuard).
  Alpine.data('scenarioEditor', () => ({
    ...unsavedGuard(),
    update() {
      const code = this.$root.querySelector('[data-language]');
      const language = this.bodyLanguage();
      if (code && code.dataset.language !== language) {
        code.dataset.language = language;
        code.dispatchEvent(new CustomEvent('code-editor:language', { detail: { language } }));
      }
    },
    bodyLanguage() {
      for (const row of this.$root.querySelectorAll('[data-header-rows] [data-header-row]')) {
        const [name, value] = row.querySelectorAll('input');
        if (name.value.trim().toLowerCase() !== 'content-type') continue;
        const v = value.value.toLowerCase();
        if (v.includes('html')) return 'HTML';
        if (v.includes('json')) return 'JSON';
        return 'Plain text';
      }
      return 'Plain text';
    },
    changed(e) {
      if (e.target.name !== 'responseHeadersEnabled') return;
      const rows = this.$root.querySelector('[data-header-rows]')?.parentElement;
      rows?.dispatchEvent(new CustomEvent(e.target.checked ? 'header-rows:ensure' : 'header-rows:clear'));
    },
  }));

  // ── Copy field (components.CopyField) ─────────────────────────────────────
  // Copies the read-only value to the clipboard and confirms with the toast in
  // data-copied. The Clipboard API needs a secure context (https or localhost); elsewhere
  // the value is selected and copied the old way, or left selected for Ctrl+C.
  Alpine.data('copyField', () => ({
    input() {
      return this.$root.querySelector('input');
    },
    select() {
      this.input().select();
    },
    async copy() {
      const input = this.input();
      const done = () => Alpine.store('toasts').add({ type: 'success', title: this.$root.dataset.copied || 'Copied' });
      try {
        await navigator.clipboard.writeText(input.value);
        done();
      } catch {
        input.select();
        if (document.execCommand('copy')) {
          done();
        } else {
          Alpine.store('toasts').add({ type: 'error', title: 'Copy failed', message: 'The text is selected: press Ctrl+C to copy it.' });
        }
      }
    },
  }));

  // ── My Account (pages.MyAccountForm, spec §10.3 M1) ───────────────────────
  // Save stays disabled while the new password and its confirmation differ; the inline
  // error shows once something is typed into the confirmation. The server checks it too.
  Alpine.data('passwordConfirm', () => ({
    mismatch: false,
    matches: true,
    init() {
      this.check();
    },
    check() {
      const value = (name) => this.$root.querySelector(`[name="${name}"]`)?.value ?? '';
      const next = value('newPassword');
      const confirm = value('confirmPassword');
      this.mismatch = next !== confirm;
      this.matches = confirm === '' || next === confirm;
    },
  }));
});

document.addEventListener('alpine:initialized', () => {
  console.info(`tmock: htmx ${htmx.version}, Alpine ${Alpine.version}`);
});
