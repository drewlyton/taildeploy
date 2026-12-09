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
interface DerivedName {
  name: string
  truncated: boolean
}

/**
 * The name the daemon derives: the project alone on the default branch,
 * "<project>-<branch>" otherwise. When the branch is unknown (the picker is empty
 * and the remote's default has not been reported) the project alone is shown,
 * which is the common case.
 */
export function deriveName(
  project: string,
  branch: string,
  defaultBranch: string | undefined,
): DerivedName {
  const projectSlug = slug(project)
  const branchSlug = slug(normalizeRef(branch))
  const isDefault =
    branch.trim() === '' ||
    (defaultBranch !== undefined && normalizeRef(branch) === normalizeRef(defaultBranch))

  const parts = isDefault ? [projectSlug] : [projectSlug, branchSlug]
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

/** The TTL in whole days a temporary deployment should carry, or undefined when
 * the value is not a positive whole number. Only digits are accepted: a
 * fractional, signed, or blank entry is not a day count the API can express, so
 * it is refused here rather than rounded or rejected by the server. */
export function ttlDays(value: string): number | undefined {
  const s = value.trim()
  if (!/^[0-9]+$/.test(s)) return undefined
  const n = Number(s)
  return Number.isSafeInteger(n) && n > 0 ? n : undefined
}

export function shortCommit(sha: string): string {
  return sha === '' ? '—' : sha.slice(0, 7)
}

export function stripScheme(url: string): string {
  return url.replace(/^https?:\/\//, '')
}

/**
 * The concise `<owner>/<repo>` a source URL points at, for a surface with no
 * room for the whole clone URL: the last two path segments, with any scheme,
 * credentials, and trailing `.git` removed. Both forms the project form accepts
 * are handled -- an https URL and the scp-like `git@host:owner/repo`. A source
 * with fewer than two path segments (a bare host, unusual but legal) falls back
 * to whatever is left rather than inventing an owner.
 */
export function shortSource(url: string): string {
  let rest = url.trim()
  if (rest === '') return ''
  // Drop the scheme when one is spelled out (https://, ssh://, git://, ...).
  rest = rest.replace(/^[a-z][a-z0-9+.-]*:\/\//i, '')
  // A scp-like URL "user@host:path" uses the colon as its first separator;
  // normalize it to a slash so both forms parse the same way.
  rest = rest.replace(/^[^/@]+@([^/:]+):/, '$1/')
  // Drop credentials left on a scheme form ("ssh://git@host/owner/repo").
  rest = rest.replace(/^[^/@]*@/, '')
  rest = rest.replace(/\.git$/i, '')
  const segments = rest.split('/').filter((s) => s !== '')
  return (segments.length > 2 ? segments.slice(-2) : segments).join('/')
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

/** A compact countdown for a temporary deployment: "expires in 3d", down to
 * "expires in 1m", then "expired" once the deadline has passed. "—" when the
 * API did not report a timestamp. Pair it with `when` for the absolute time. */
export function expiresIn(iso: string): string {
  if (iso === '') return '—'
  const t = Date.parse(iso)
  if (Number.isNaN(t)) return '—'
  const s = Math.round((t - Date.now()) / 1000)
  if (s <= 0) return 'expired'
  if (s < 3600) return `expires in ${Math.max(1, Math.round(s / 60))}m`
  if (s < 86400) return `expires in ${Math.round(s / 3600)}h`
  return `expires in ${Math.round(s / 86400)}d`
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

/**
 * An argv as the space-separated string a form starts a command field with.
 * Deliberately the inverse of `argv` only for a command whose arguments carry
 * no whitespace: joining and re-splitting regroups an argument that does, so a
 * caller that has to preserve one keeps the loaded argv rather than
 * round-tripping through this.
 */
export function argvLine(parts: string[] | undefined): string {
  return parts === undefined ? '' : parts.join(' ')
}

/**
 * Why the API would refuse this `run.command`, or undefined when it would not.
 * Mirrors deploy.validateCommand: systemd resolves ExecStart's first token as an
 * absolute path or a bare name on PATH and never against WorkingDirectory, so
 * "../devcontrol" fails at start even when the build that wrote it succeeded. A
 * bare name ("go") and an absolute path are both legal; a token that starts
 * with a ${PLACEHOLDER} is left to expansion, because the placeholders that name
 * a directory (${RELEASE}, ${SRC}, ${DATA}) expand to absolute paths. The Go
 * rule and this one must not drift.
 */
export function runCommandError(command: string[] | undefined): string | undefined {
  if (command === undefined || command.length === 0) return undefined
  const first = command[0]
  if (!first.includes('/') || first.startsWith('/') || first.startsWith('${')) {
    return undefined
  }
  return `"${first}" starts with a relative path; systemd resolves the first argument as an absolute path or a bare name on PATH, never against the working directory. Use ${'${RELEASE}'}/<binary>, ${'${SRC}'}/<script>, or an explicit ["/bin/sh","-c","..."].`
}

