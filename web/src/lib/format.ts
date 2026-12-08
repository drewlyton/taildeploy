/**
 * Presentation helpers. The naming logic mirrors internal/naming so the form's
 * derived-name preview agrees with what the daemon will actually store; the two
 * must not drift.
 */

const MAX_LABEL_LEN = 63

/** Reduce a string to a clean DNS label: lowercase alphanumerics, runs of every
 * other character collapsed to one hyphen, no leading or trailing hyphen.
 * Mirrors naming.Slug. */
export function slug(s: string): string {
  let out = ''
  let trailingHyphen = false
  for (const ch of s) {
    if ((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9')) {
      out += ch
      trailingHyphen = false
    } else if (ch >= 'A' && ch <= 'Z') {
      out += ch.toLowerCase()
      trailingHyphen = false
    } else if (!trailingHyphen && out.length > 0) {
      out += '-'
      trailingHyphen = true
    }
  }
  return out.replace(/-+$/, '')
}

function normalizeRef(ref: string): string {
  const r = ref.trim()
  for (const prefix of ['refs/heads/', 'refs/tags/', 'refs/remotes/']) {
    if (r.startsWith(prefix)) return r.slice(prefix.length)
  }
  return r
}

/** A derived deployment name and whether the server will add a short hash
 * because it exceeds the 63-character label limit. */
export interface DerivedName {
  name: string
  truncated: boolean
}

/**
 * The name the daemon derives: the repo alone on the default branch,
 * "<repo>-<branch>" otherwise. When the branch is unknown (the picker is empty
 * and the remote's default has not been reported) the repo alone is shown,
 * which is the common case.
 */
export function deriveName(
  repo: string,
  branch: string,
  defaultBranch: string | undefined,
): DerivedName {
  const repoSlug = slug(repo)
  const branchSlug = slug(normalizeRef(branch))
  const isDefault =
    branch.trim() === '' ||
    (defaultBranch !== undefined && normalizeRef(branch) === defaultBranch)

  const parts = isDefault ? [repoSlug] : [repoSlug, branchSlug]
  let name = parts.filter((p) => p !== '').join('-').replace(/^-+|-+$/g, '')
  if (name === '') name = 'taildeploy'
  if (name.length <= MAX_LABEL_LEN) return { name, truncated: false }

  const prefix = name.slice(0, MAX_LABEL_LEN - 8).replace(/-+$/, '') || 'taildeploy'
  return { name: `${prefix}-…`, truncated: true }
}

/** A name the API will accept: a clean label, not "ui". Mirrors
 * deploy.validateName. */
export function nameError(name: string): string | undefined {
  if (name === '') return 'A name is required.'
  if (name === 'ui') return '"ui" is reserved for the daemon\'s own node.'
  if (slug(name) !== name) return `Use a clean label: "${slug(name)}".`
  return undefined
}

export function shortCommit(sha: string): string {
  return sha === '' ? '—' : sha.slice(0, 7)
}

export function stripScheme(url: string): string {
  return url.replace(/^https?:\/\//, '')
}

/** A compact relative age, stable enough that polling does not twitch it. */
export function age(iso: string): string {
  if (iso === '') return '—'
  const t = Date.parse(iso)
  if (Number.isNaN(t)) return '—'
  const s = Math.max(0, Math.round((Date.now() - t) / 1000))
  if (s < 60) return `${s}s ago`
  if (s < 3600) return `${Math.round(s / 60)}m ago`
  if (s < 86400) return `${Math.round(s / 3600)}h ago`
  return `${Math.round(s / 86400)}d ago`
}

export function when(iso: string): string {
  if (iso === '') return '—'
  const t = Date.parse(iso)
  if (Number.isNaN(t)) return '—'
  return new Date(t).toLocaleString()
}

/**
 * Split a command line into argv on whitespace. Deliberately not shell-aware:
 * run.command is an argv array, never a shell string, so the UI must not imply
 * quoting or pipes work. Each token is one argument.
 */
export function argv(s: string): string[] | undefined {
  const parts = s.trim().split(/\s+/).filter((p) => p !== '')
  return parts.length > 0 ? parts : undefined
}

export function commandLine(cmd: string[] | undefined): string {
  return cmd === undefined ? '' : cmd.join(' ')
}
