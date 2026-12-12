import { createHash, randomBytes } from 'node:crypto'
import { HTTPError } from './authz.mjs'
import { limits } from './config.mjs'
import { emailTypes, placeholder, renderEmail, templateFor } from './email.mjs'

// Email templates (ADR-1190): the owner edits the wording of the emails the
// Auth app sends through /admin/v1/emails; email.mjs holds the defaults and
// renders, gregale_auth.email_templates (sql/0014) keeps the owner's.

// emailTemplate checks an owner's template for one type and returns it
// normalized: line endings as \n, no surrounding blank space.
export function emailTemplate(type, input) {
  const spec = emailTypes[type]
  if (!spec) throw new HTTPError(404, 'unknown_email_type')
  if (input === null || typeof input !== 'object' || Array.isArray(input) || Object.keys(input).some(k => k !== 'subject' && k !== 'body')) throw new HTTPError(400, 'invalid_template')
  const subject = typeof input.subject === 'string' ? input.subject.trim() : ''
  if (!subject || [...subject].length > limits.emailSubjectChars || /[\u0000-\u001f\u007f]/.test(subject)) throw new HTTPError(400, 'invalid_subject')
  const body = typeof input.body === 'string' ? input.body.replace(/\r\n?/g, '\n').trim() : ''
  if (!body || Buffer.byteLength(body) > limits.emailBodyBytes || /[\u0000-\u0008\u000b-\u001f\u007f]/.test(body)) throw new HTTPError(400, 'invalid_body')
  for (const text of [subject, body]) {
    for (const [, name] of text.matchAll(placeholder)) if (!spec.placeholders.includes(name)) throw new HTTPError(400, 'unknown_placeholder')
    if (/\{\{|\}\}/.test(text.replace(placeholder, ''))) throw new HTTPError(400, 'invalid_placeholder')
  }
  // A link or code in a subject would show in inbox previews and logs.
  if ([...subject.matchAll(placeholder)].some(([, name]) => name === 'link' || name === 'code')) throw new HTTPError(400, 'invalid_subject')
  return { subject, body }
}

function view(type, stored) {
  const spec = emailTypes[type]
  return { type, subject: (stored ?? spec).subject, body: (stored ?? spec).body, custom: Boolean(stored), placeholders: spec.placeholders, updated_at: stored?.updated_at ?? null }
}

// Example values for previews, only those the type's emails carry; links
// point at the Auth app but hold no working token.
function sampleValues(type, { api, external, app }, to) {
  const all = {
    app, email: to, new_email: 'new.address@example.com', org: 'Acme', title: 'Checkout errors are fixed', body: 'Some checkouts failed between 09:10 and 09:40 UTC. They work again; no payment was taken twice.', event: 'Your password was changed', code: '123456', device: 'Firefox on macOS', network: '203.0.113.7', time: '2026-01-02 03:04 UTC',
    link: type === 'organization_invitation' ? `${external}/ui/invitation#token=preview` : type === 'signup_approved' ? `${external}/ui/sign-up` : `${api}/verify?token=preview&type=${type}`,
  }
  return Object.fromEntries(emailTypes[type].placeholders.map(name => [name, all[name]]))
}

const recipient = /^[^\s@<>"]+@[^\s@<>"]+\.[^\s@<>"]+$/

// emailRoute serves /admin/v1/emails: list, read, change and reset
// templates, and preview one with example values, optionally sent to an
// address through the configured provider.
export async function emailRoute({ pool, mailer, api, external, app }, method, parts, body) {
  const type = parts[1]
  if (type !== undefined && !emailTypes[type]) throw new HTTPError(404, 'unknown_email_type')
  const stored = async () => Object.fromEntries((await pool.query('SELECT type, subject, body, updated_at FROM gregale_auth.email_templates')).rows.map(row => [row.type, { subject: row.subject, body: row.body, updated_at: row.updated_at }]))
  if (parts.length === 1 && method === 'GET') {
    const rows = await stored()
    return [200, { emails: Object.keys(emailTypes).map(name => view(name, rows[name])) }]
  }
  if (parts.length === 2 && method === 'GET') return [200, view(type, (await stored())[type])]
  // PATCH changes the subject, the body or both; the rest stays as it is.
  if (parts.length === 2 && method === 'PATCH') {
    if (body === null || typeof body !== 'object' || Array.isArray(body)) throw new HTTPError(400, 'invalid_template')
    const current = templateFor(await stored(), type)
    const { subject, body: text } = emailTemplate(type, { subject: current.subject, body: current.body, ...body })
    const { rows: [row] } = await pool.query(`INSERT INTO gregale_auth.email_templates (type, subject, body) VALUES ($1, $2, $3)
      ON CONFLICT (type) DO UPDATE SET subject = EXCLUDED.subject, body = EXCLUDED.body, updated_at = now() RETURNING type, subject, body, updated_at`, [type, subject, text])
    return [200, view(type, row)]
  }
  if (parts.length === 2 && method === 'DELETE') {
    await pool.query('DELETE FROM gregale_auth.email_templates WHERE type = $1', [type])
    return [200, view(type, null)]
  }
  if (parts.length === 3 && parts[2] === 'preview' && method === 'POST') {
    const { send_to: sendTo, subject, body: text } = body ?? {}
    if (sendTo !== undefined && (typeof sendTo !== 'string' || sendTo.length > 320 || !recipient.test(sendTo))) throw new HTTPError(400, 'invalid_send_to')
    const template = subject === undefined && text === undefined ? templateFor(await stored(), type) : emailTemplate(type, { subject, body: text })
    const message = renderEmail(sendTo ?? 'person@example.com', template, sampleValues(type, { api, external, app }, sendTo ?? 'person@example.com'))
    if (sendTo !== undefined) {
      if (!mailer) throw new HTTPError(409, 'email_provider_unconfigured')
      await mailer.send(message, `preview-${randomBytes(8).toString('hex')}`)
    }
    return [200, { subject: message.subject, text: message.text, html: message.html, sent: sendTo !== undefined }]
  }
  throw new HTTPError(404, 'not_found')
}

const uuidPattern = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/
const defaultNotifyRoles = ['owner', 'admin']

// notifyRequest checks POST /admin/v1/orgs/<id>/notify: a title (the
// subject), a plain-text body, optionally the roles to mail (owners and
// admins when left out) and a key that makes a retry send nothing twice.
export function notifyRequest(input) {
  if (input === null || typeof input !== 'object' || Array.isArray(input) || Object.keys(input).some(k => !['title', 'body', 'roles', 'idempotency_key'].includes(k))) throw new HTTPError(400, 'invalid_notification')
  const title = typeof input.title === 'string' ? input.title.trim() : ''
  if (!title || [...title].length > limits.emailSubjectChars || /[\u0000-\u001f\u007f]/.test(title)) throw new HTTPError(400, 'invalid_title')
  const text = typeof input.body === 'string' ? input.body.replace(/\r\n?/g, '\n').trim() : ''
  if (!text || Buffer.byteLength(text) > limits.emailBodyBytes || /[\u0000-\u0008\u000b-\u001f\u007f]/.test(text)) throw new HTTPError(400, 'invalid_body')
  let roles = defaultNotifyRoles
  if (input.roles !== undefined) {
    if (!Array.isArray(input.roles) || input.roles.length === 0 || input.roles.length > limits.notifyRoles || input.roles.some(r => typeof r !== 'string' || !r || r.length > limits.roleNameChars)) throw new HTTPError(400, 'invalid_roles')
    roles = [...new Set(input.roles)]
  }
  const key = input.idempotency_key
  if (key !== undefined && (typeof key !== 'string' || !/^[\x21-\x7e]{1,200}$/.test(key))) throw new HTTPError(400, 'invalid_idempotency_key')
  return { title, body: text, roles, idempotencyKey: key ?? randomBytes(16).toString('hex') }
}

// notifyOrg mails a customer update (the customer_update template) to the
// members of an organization who hold one of the roles, each once, through
// the owner's email provider. Each send carries a key derived from the
// request's key and the member, so a retried request (a workflow re-running
// a step) is not sent twice by providers that honour idempotency keys. It
// stops at the first provider error and reports it, so the caller retries.
export async function notifyOrg({ pool, mailer, app }, org, input) {
  if (!uuidPattern.test(org ?? '')) throw new HTTPError(400, 'invalid_id')
  const request = notifyRequest(input)
  if (!mailer) throw new HTTPError(409, 'email_provider_unconfigured')
  const { rows: [found] } = await pool.query('SELECT id, name FROM gregale_auth.organizations WHERE id = $1', [org])
  if (!found) throw new HTTPError(404, 'not_found')
  const { rows: members } = await pool.query(`SELECT DISTINCT ON (lower(u.email)) m.user_id, u.email FROM gregale_auth.memberships m JOIN auth.users u ON u.id = m.user_id
    WHERE m.org_id = $1 AND m.role = ANY($2::text[]) AND u.email IS NOT NULL AND u.email <> '' AND u.deleted_at IS NULL ORDER BY lower(u.email), m.user_id LIMIT $3`, [org, request.roles, limits.teamMembers])
  const { rows: stored } = await pool.query("SELECT subject, body FROM gregale_auth.email_templates WHERE type = 'customer_update'")
  const template = stored[0] ?? emailTypes.customer_update
  for (const member of members) {
    const message = renderEmail(member.email, template, { app, email: member.email, org: found.name, title: request.title, body: request.body })
    const key = createHash('sha256').update(`${request.idempotencyKey}\n${member.user_id}`).digest('hex').slice(0, 48)
    await mailer.send(message, `notify-${key}`)
  }
  return [200, { organization: found.id, roles: request.roles, sent: members.length }]
}
