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
const ENV_KEY = /^[A-Za-z_][A-Za-z0-9_]*$/

/** A control character: a byte below 0x20, or DEL. Mirrors units.ValidateEnv,
 * which refuses these because systemd will not carry them in an environment
 * value. JS code units above 0x7f are left alone, which is what the byte-wise
 * Go check does to non-ASCII UTF-8 too. */
const ENV_CONTROL_CHAR = /[\u0000-\u001f\u007f]/

/**
 * How a caller reads a row with a blank value.
 *
 * systemd carries an empty value — it sets the variable to the empty string —
 * and units.ValidateEnv accepts it, so `{"FOO": ""}` is a legal declaration and
 * the server stores it. A form therefore has to decide what a blank value
 * means, and the two forms decide differently:
 *
 * - The project form sets `allowEmptyValue`, because a project write replaces
 *   `run.env` wholesale: an empty value is the only way to keep a key with
 *   nothing in it, and refusing it would leave an entry the API accepted
 *   unsavable from the UI.
 * - The deployment create form leaves it off: there a blank value means "leave
 *   this key to the project", so the row is dropped rather than sent as "".
 */
export interface EnvOptions {
  allowEmptyValue?: boolean
}

/**
 * Why the API would refuse this row, or undefined when it would not. A row with
 * nothing in it is not an error — it is simply not sent. A row the user has
 * started, though, must carry a name, and a value unless the caller allows an
 * empty one: a blank name would be a junk entry, and where the caller does not
 * allow it a blank value would silently mean something the user did not ask
 * for. The rules mirror units.ValidateEnv: `[A-Za-z_][A-Za-z0-9_]*` names, no
 * repeated names, and no control character in a value.
 */
export function envRowError(
  row: EnvRow,
  rows: EnvRow[],
  options?: EnvOptions,
): string | undefined {
  if (row.key === '' && row.value === '') return undefined
  if (row.key === '') return 'A name is required.'
  if (!ENV_KEY.test(row.key)) {
    return 'A name starts with a letter or underscore and uses only letters, digits, and underscores.'
  }
  if (row.value === '' && options?.allowEmptyValue !== true) {
    return 'A value is required.'
  }
  if (row.value !== '' && ENV_CONTROL_CHAR.test(row.value)) {
    return 'A value cannot contain control characters.'
  }
  if (rows.some((other) => other.id !== row.id && other.key === row.key)) {
    return 'This name is already used by another variable.'
  }
  return undefined
}

/** The request's `run.env`, built from the rows that are filled in. Empty rows,
 * and any blank name, are left out rather than sent as an empty string, so the
 * project's declared env still applies to everything unnamed. A blank value is
 * left out too unless the caller allows one — see EnvOptions. */
export function envFromRows(
  rows: EnvRow[],
  options?: EnvOptions,
): Record<string, string> | undefined {
  const env: Record<string, string> = {}
  let any = false
  for (const row of rows) {
    if (row.key === '') continue
    if (row.value === '' && options?.allowEmptyValue !== true) continue
    env[row.key] = row.value
    any = true
  }
  return any ? env : undefined
}
