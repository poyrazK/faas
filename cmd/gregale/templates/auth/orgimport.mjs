import { HTTPError } from './authz.mjs'
import { limits } from './config.mjs'

// Importing organizations (ADR-20261130090000 slice 4): the CLI converts an
// Auth0 or Clerk export into organizations with stable ids and their members
// by the ids their users were imported with. Re-running is safe: an
// organization already here keeps its name and slug and gains only members
// it lacks. A role the app does not define becomes 'member' and is counted,
// so the owner can define it (AUTH_AUTHZ) and change those members.

const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/
const slugFormat = /^[a-z0-9][a-z0-9-]{1,62}$/

// orgImportRecord validates one organization before anything is written.
export function orgImportRecord(org) {
  if (!org || typeof org !== 'object' || Array.isArray(org) || Object.keys(org).some(k => !['id', 'slug', 'name', 'members'].includes(k))) throw new HTTPError(400, 'invalid_record')
  if (typeof org.id !== 'string' || !uuid.test(org.id)) throw new HTTPError(400, 'invalid_id')
  if (typeof org.slug !== 'string' || !slugFormat.test(org.slug)) throw new HTTPError(400, 'invalid_slug')
  if (typeof org.name !== 'string' || org.name.length < 1 || [...org.name].length > limits.orgNameChars) throw new HTTPError(400, 'invalid_name')
  const members = org.members ?? []
  if (!Array.isArray(members) || members.length > limits.orgImportMembers) throw new HTTPError(400, 'invalid_members')
  for (const member of members) {
    if (!member || typeof member !== 'object' || typeof member.user_id !== 'string' || !uuid.test(member.user_id) || typeof member.role !== 'string' || member.role.length > limits.orgImportRoleChars) throw new HTTPError(400, 'invalid_members')
  }
  return { id: org.id, slug: org.slug, name: org.name, members: members.map(m => ({ user_id: m.user_id, role: m.role })) }
}

const membersSQL = `WITH m AS (SELECT * FROM jsonb_to_recordset($2::jsonb) AS m(user_id uuid, role text)),
  r AS (SELECT DISTINCT ON (m.user_id) m.user_id, coalesce(roles.name, 'member') AS role, roles.name IS NULL AS defaulted
    FROM m JOIN auth.users u ON u.id = m.user_id AND u.deleted_at IS NULL LEFT JOIN gregale_auth.roles roles ON roles.name = m.role
    ORDER BY m.user_id, CASE coalesce(roles.name, 'member') WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 WHEN 'member' THEN 3 ELSE 2 END),
  ins AS (INSERT INTO gregale_auth.memberships (org_id, user_id, role) SELECT $1, user_id, role FROM r ON CONFLICT DO NOTHING RETURNING user_id)
SELECT (SELECT count(DISTINCT user_id) FROM m)::int AS given, (SELECT count(*) FROM r)::int AS found,
  (SELECT count(*) FROM r WHERE defaulted AND user_id IN (SELECT user_id FROM ins))::int AS defaulted, (SELECT count(*) FROM ins)::int AS added`

// importOrgs writes a batch, one transaction per organization, and reports
// skipped organizations by index with members added, not found (never
// imported, or deleted) and given 'member' for an undefined role, and the
// organizations left without an owner.
export async function importOrgs(pool, orgs) {
  if (!Array.isArray(orgs) || orgs.length === 0 || orgs.length > limits.importBatch) throw new HTTPError(400, 'invalid_batch')
  const result = { created: 0, existing: 0, skipped: [], members: { added: 0, missing: 0, defaulted_role: 0 }, without_owner: [] }
  const seen = new Set()
  for (const [index, raw] of orgs.entries()) {
    let org
    try {
      org = orgImportRecord(raw)
      if (seen.has(`id:${org.id}`) || seen.has(`slug:${org.slug}`)) throw new HTTPError(400, 'duplicate_in_batch')
      seen.add(`id:${org.id}`).add(`slug:${org.slug}`)
    } catch (err) {
      result.skipped.push({ index, code: err.code })
      continue
    }
    const client = await pool.connect()
    try {
      await client.query('BEGIN')
      const inserted = await client.query('INSERT INTO gregale_auth.organizations (id, slug, name) VALUES ($1, $2, $3) ON CONFLICT (id) DO NOTHING RETURNING id', [org.id, org.slug, org.name])
      const { rows: [counts] } = await client.query(membersSQL, [org.id, JSON.stringify(org.members)])
      // Owner-only actions need an owner; one left without is reported. An
      // organization past the team page's member limit could not be
      // managed there, so it is not imported (members added to one already
      // here count too).
      const { rows: [after] } = await client.query(`SELECT EXISTS (SELECT 1 FROM gregale_auth.memberships WHERE org_id = $1 AND role = 'owner') AS owned,
        (SELECT count(*) FROM gregale_auth.memberships WHERE org_id = $1)::int AS members`, [org.id])
      if (after?.members > limits.teamMembers) {
        await client.query('ROLLBACK')
        result.skipped.push({ index, code: 'too_many_members' })
        continue
      }
      await client.query('COMMIT')
      if (!after?.owned) result.without_owner.push(index)
      if (inserted.rowCount > 0) result.created++
      else result.existing++
      result.members.added += counts.added
      result.members.missing += counts.given - counts.found
      result.members.defaulted_role += counts.defaulted
    } catch (err) {
      await client.query('ROLLBACK').catch(() => {})
      if (err?.code === '23505') result.skipped.push({ index, code: 'slug_taken' })
      else {
        console.error(JSON.stringify({ level: 'error', event: 'org_import_failed', sqlstate: err?.code ?? null }))
        throw new HTTPError(503, 'auth_unavailable')
      }
    } finally {
      client.release()
    }
  }
  return result
}
