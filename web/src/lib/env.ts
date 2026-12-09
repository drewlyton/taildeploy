/**
 * The environment editor's rules. They mirror units.ValidateEnv so an illegal
 * entry is reported on the row rather than as a 422 after the request; the two
 * must not drift.
 */

/** One row of the environment editor. `key` and `value` are exactly what the
 * request would carry — never trimmed — so the client validates the bytes the
 * server will see. */
export interface EnvRow {
  id: number
  key: string
  value: string
}

/** A legal systemd environment variable name. Mirrors the rule units.ValidateEnv
 * enforces, which is the regexp the API's 422 for run.env is built on. */
export const ENV_KEY = /^[A-Za-z_][A-Za-z0-9_]*$/

/** A control character: a byte below 0x20, or DEL. Mirrors units.ValidateEnv,
 * which refuses these because systemd will not carry them in an environment
 * value. JS code units above 0x7f are left alone, which is what the byte-wise
 * Go check does to non-ASCII UTF-8 too. */
export const ENV_CONTROL_CHAR = /[\u0000-\u001f\u007f]/

/**
 * Why the API would refuse this row, or undefined when it would not. A row with
 * nothing in it is not an error — it is simply not sent. A row the user has
 * started, though, must carry both halves: a blank name would be a junk entry
 * and a blank value would silently mean something the user did not ask for.
 * The rules mirror units.ValidateEnv: `[A-Za-z_][A-Za-z0-9_]*` names, no
 * repeated names, and no control character in a value.
 */
export function envRowError(row: EnvRow, rows: EnvRow[]): string | undefined {
  if (row.key === '' && row.value === '') return undefined
  if (row.key === '') return 'A name is required.'
  if (!ENV_KEY.test(row.key)) {
    return 'A name starts with a letter or underscore and uses only letters, digits, and underscores.'
  }
  if (row.value === '') return 'A value is required.'
  if (ENV_CONTROL_CHAR.test(row.value)) {
    return 'A value cannot contain control characters.'
  }
  if (rows.some((other) => other.id !== row.id && other.key === row.key)) {
    return 'This name is already used by another variable.'
  }
  return undefined
}

/** The request's `run.env`, built from the rows that are fully filled in. Empty
 * rows, and any blank name or value, are left out rather than sent as an empty
 * string, so the project's declared env still applies to everything unnamed. */
export function envFromRows(rows: EnvRow[]): Record<string, string> | undefined {
  const env: Record<string, string> = {}
  let any = false
  for (const row of rows) {
    if (row.key === '' || row.value === '') continue
    env[row.key] = row.value
    any = true
  }
  return any ? env : undefined
}
