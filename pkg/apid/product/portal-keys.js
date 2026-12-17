(() => {
  'use strict';
  // Workspace API keys (ADR-20261216185411). The secret is shown once, in
  // this page only; it is never stored.
  const node = (tag, text = '') => { const el = document.createElement(tag); el.textContent = text; return el; };
  const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
  const permissionLabels = { 'work:read': 'View work', 'work:run': 'Run work', 'billing:read': 'View billing' };
  const states = { active: 'Active', expired: 'Expired', revoked: 'Revoked' };
  const day = value => new Date(value).toISOString().slice(0, 10);
  const valid = k => k && uuid.test(k.id) && /^gpk_[0-9a-f]{8}$/.test(k.prefix) && typeof k.name === 'string' && Object.hasOwn(states, k.state) &&
    Array.isArray(k.permissions) && k.permissions.every(p => Object.hasOwn(permissionLabels, p)) && Number.isFinite(new Date(k.expires_at).getTime()) &&
    (k.features === undefined || Array.isArray(k.features) && k.features.every(f => typeof f === 'string'));
  globalThis.GregaleProductKeys = class {
    constructor(host) {
      this.host = host; this.reset(); const $ = host.$;
      $('keys-form').onsubmit = event => { event.preventDefault(); return this.action(() => this.create()); };
      $('keys-refresh').onclick = () => this.action(() => this.load());
      $('keys-secret-done').onclick = () => { $('keys-secret').textContent = ''; $('keys-secret-box').hidden = true; };
    }
    active() { return Boolean(this.host.view()) && this.host.allowed('manage_keys'); }
    reset() {
      this.request = (this.request || 0) + 1; this.busy = false; const $ = this.host.$;
      $('keys-section').hidden = true; $('keys-list').replaceChildren(); $('keys-status').textContent = ''; $('keys-secret').textContent = ''; $('keys-secret-box').hidden = true;
    }
    sync() {
      const $ = this.host.$; $('keys-section').hidden = !this.active();
      for (const [id, permission] of [['keys-run', 'run_work'], ['keys-read', 'view_work'], ['keys-billing', 'view_billing']]) { $(id).disabled = !this.host.allowed(permission); if ($(id).disabled) $(id).checked = false; }
    }
    async connect() { this.sync(); if (this.active()) await this.action(() => this.load()); }
    async action(task) {
      const at = this.host.epoch();
      try { if (this.active() && !this.busy) await task(); }
      catch (error) { if (at === this.host.epoch()) this.host.$('keys-status').textContent = error.message; }
    }
    async load() {
      const at = this.host.epoch(), request = ++this.request, $ = this.host.$;
      const page = await this.host.api(`${this.host.base()}/keys`);
      this.host.current(at); if (request !== this.request) return;
      if (!Array.isArray(page?.keys) || !page.keys.every(valid)) throw new Error('API keys could not be checked. Refresh to try again.');
      $('keys-list').replaceChildren();
      for (const k of page.keys) {
        const row = node('li', `${k.name} · ${k.prefix}… · ${k.permissions.map(p => permissionLabels[p]).join(', ')}${k.features?.length ? ` · Features: ${k.features.join(', ')}` : ''}${k.monthly_starts ? ` · ${k.monthly_starts} starts a month` : ''}${k.monthly_units ? ` · ${k.monthly_units} units a month` : ''} · ${states[k.state]} · ${k.state === 'revoked' ? `Revoked ${day(k.revoked_at)}` : `Expires ${day(k.expires_at)}`}${k.last_used_at ? ` · Last used ${day(k.last_used_at)}` : ' · Never used'}`);
        if (k.state === 'active') {
          const rotate = node('button', 'Rotate'), revoke = node('button', 'Revoke');
          rotate.className = 'secondary'; revoke.className = 'secondary';
          rotate.onclick = () => this.action(() => this.rotate(k));
          revoke.onclick = () => this.action(() => this.revoke(k));
          row.append(' ', rotate, ' ', revoke);
        }
        $('keys-list').append(row);
      }
      if (!page.keys.length) $('keys-list').append(node('li', 'No API keys yet.'));
    }
    async send(path, method, body, done) {
      const at = this.host.epoch(), $ = this.host.$;
      this.busy = true;
      try {
        const out = await this.host.api(`${this.host.base()}${path}`, { method, body: body === undefined ? undefined : JSON.stringify(body) });
        this.host.current(at); return out;
      } finally { if (at === this.host.epoch()) this.busy = false; $('keys-status').textContent = done; }
    }
    shown(created) {
      const $ = this.host.$;
      if (!created || typeof created.secret !== 'string' || !valid(created.key) || !created.secret.startsWith(`${created.key.prefix}_`)) throw new Error('The new key could not be checked. Revoke it from the list and try again.');
      $('keys-secret').textContent = created.secret; $('keys-secret-box').hidden = false;
    }
    async create() {
      const $ = this.host.$, permissions = [];
      if ($('keys-read').checked) permissions.push('work:read');
      if ($('keys-run').checked) permissions.push('work:run');
      if ($('keys-billing').checked) permissions.push('billing:read');
      const features = $('keys-features').value.split(',').map(f => f.trim()).filter(Boolean);
      const body = { name: $('keys-name').value.trim(), permissions, features: features.length ? features : undefined };
      const days = Number($('keys-days').value || 0), starts = Number($('keys-starts').value || 0);
      if (days) body.expires_in_days = days;
      if (starts) body.monthly_starts = starts;
      this.shown(await this.send('/keys', 'POST', body, 'Key created. Copy it now; it is not shown again.'));
      $('keys-form').reset(); await this.load();
    }
    async rotate(k) {
      if (!this.host.confirm(`Create a replacement for ${k.name}? The current key keeps working until ${day(k.expires_at)} or until you revoke it.`)) return;
      this.shown(await this.send(`/keys/${encodeURIComponent(k.id)}/rotate`, 'POST', undefined, 'Replacement created. Copy it now, move your callers to it, then revoke the old key.'));
      await this.load();
    }
    async revoke(k) {
      if (!this.host.confirm(`Revoke ${k.name}? Calls with it stop at once.`)) return;
      await this.send(`/keys/${encodeURIComponent(k.id)}`, 'DELETE', undefined, `${k.name} revoked.`);
      await this.load();
    }
  };
})();
