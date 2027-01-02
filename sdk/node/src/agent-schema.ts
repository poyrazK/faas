// Tool and result schemas of agents: a JSON Schema, or a schema of a library
// that implements Standard Schema and Standard JSON Schema, such as Zod 4.2.

export type JSONSchema = Record<string, unknown>;

type Issue = { message: string; path?: ReadonlyArray<PropertyKey | { key: PropertyKey }> };

/** The parts of Standard Schema and Standard JSON Schema that agents use. */
export interface StandardSchema<Output = unknown> {
  readonly '~standard': {
    readonly version: 1;
    readonly vendor: string;
    readonly validate: (value: unknown) => { value: Output; issues?: undefined } | { issues: readonly Issue[] }
      | Promise<{ value: Output; issues?: undefined } | { issues: readonly Issue[] }>;
    readonly types?: { readonly input: unknown; readonly output: Output } | undefined;
    readonly jsonSchema?: {
      readonly input: (options: { target: 'draft-2020-12' }) => JSONSchema;
      readonly output?: (options: { target: 'draft-2020-12' }) => JSONSchema;
    };
  };
}

export function isStandardSchema(schema: unknown): schema is StandardSchema {
  return (typeof schema === 'object' || typeof schema === 'function') && schema !== null && '~standard' in schema;
}

/**
 * The JSON Schema a model and the platform are given for `schema`: of what goes
 * into it, or with `side: 'output'` of what it makes of that.
 */
export function toJSONSchema(schema: JSONSchema | StandardSchema, what: string, side: 'input' | 'output' = 'input'): JSONSchema {
  let json: JSONSchema;
  if (isStandardSchema(schema)) {
    const convert = schema['~standard'].jsonSchema?.input;
    if (!convert) {
      throw new Error(`${what}: this ${schema['~standard'].vendor} version cannot write JSON Schema; use Zod 4.2 or later, or pass a JSON Schema`);
    }
    json = { ...(side === 'output' ? outputSchema(schema, what) : undefined) ?? convert({ target: 'draft-2020-12' }) };
    delete json.$schema;
  } else {
    json = schema;
  }
  if (!json || typeof json !== 'object' || json.type !== 'object') throw new Error(`${what} must describe an object`);
  return json;
}

// Undefined when the library describes only what goes in.
function outputSchema(schema: StandardSchema, what: string): JSONSchema | undefined {
  try {
    return schema['~standard'].jsonSchema?.output?.({ target: 'draft-2020-12' });
  } catch (error) {
    throw new Error(`${what}: what the schema returns cannot be written as JSON Schema (${error instanceof Error ? error.message : String(error)}); `
      + 'say what a transform returns, for example .transform(Number).pipe(z.number())');
  }
}

/** Checks `value` and returns what the schema makes of it. A JSON Schema is not checked here. */
export async function parseWith<T>(schema: JSONSchema | StandardSchema<T>, value: unknown): Promise<T> {
  if (!isStandardSchema(schema)) return value as T;
  const result = await schema['~standard'].validate(value);
  if (!result.issues) return result.value as T;
  const issues = result.issues.slice(0, 5).map((issue) => {
    const path = (issue.path ?? []).map((part) => String(typeof part === 'object' ? part.key : part)).join('.');
    return path ? `${path}: ${issue.message}` : issue.message;
  });
  throw new Error(`invalid input: ${issues.join('; ')}`);
}
