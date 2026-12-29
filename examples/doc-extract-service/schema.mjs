// Checks a buyer's JSON Schema against what Claude's structured outputs take,
// before anything is spent on the document.

const MAX_BYTES = 16_000;
const MAX_DEPTH = 10;
const MAX_FIELDS = 200;
const KEYWORDS = new Set([
  "type", "properties", "required", "additionalProperties", "items", "enum", "const", "anyOf", "format", "title", "description",
]);
const TYPES = new Set(["object", "array", "string", "integer", "number", "boolean", "null"]);
const FORMATS = new Set(["date-time", "time", "date", "duration", "email", "hostname", "uri", "ipv4", "ipv6", "uuid"]);

const isObject = (v) => v !== null && typeof v === "object" && !Array.isArray(v);

/** Returns the schema the model gets, or throws an Error that says what to change. */
export function checkSchema(schema) {
  if (!isObject(schema) || schema.type !== "object") throw new Error('"schema" must be a JSON Schema with type "object"');
  if (Buffer.byteLength(JSON.stringify(schema)) > MAX_BYTES) throw new Error(`"schema" takes at most ${MAX_BYTES / 1000} KB`);
  let fields = 0;
  const walk = (node, at, depth) => {
    const refuse = (why) => {
      throw new Error(`"schema" at ${at || "/"}: ${why}`);
    };
    if (!isObject(node)) refuse("must be an object");
    if (depth > MAX_DEPTH) refuse(`is more than ${MAX_DEPTH} levels deep`);
    for (const key of Object.keys(node)) if (!KEYWORDS.has(key)) refuse(`${key} is not supported`);
    const types = node.type === undefined ? [] : [node.type].flat();
    if (!types.every((t) => TYPES.has(t))) refuse("type is not a JSON Schema type");
    if (!types.length && !("enum" in node) && !("const" in node) && !("anyOf" in node)) refuse("needs a type");
    if ("format" in node && !FORMATS.has(node.format)) refuse(`format ${node.format} is not supported`);
    const out = { ...node };
    if (types.includes("object")) {
      if (!isObject(node.properties) || !Object.keys(node.properties).length) refuse("an object must list its properties");
      if ((node.additionalProperties ?? false) !== false) refuse("additionalProperties must be false");
      const names = Object.keys(node.properties);
      if ((fields += names.length) > MAX_FIELDS) refuse(`the schema has more than ${MAX_FIELDS} fields`);
      const required = node.required ?? [];
      if (!Array.isArray(required) || !required.every((n) => names.includes(n))) refuse("required must name listed properties");
      out.properties = Object.fromEntries(names.map((n) => [n, walk(node.properties[n], `${at}/${n}`, depth + 1)]));
      out.additionalProperties = false;
    } else if ("properties" in node || "required" in node || "additionalProperties" in node) {
      refuse('properties need type "object"');
    }
    if (types.includes("array")) {
      if (!("items" in node)) refuse("an array must describe its items");
      out.items = walk(node.items, `${at}/items`, depth + 1);
    } else if ("items" in node) {
      refuse('items need type "array"');
    }
    if ("anyOf" in node) {
      if (!Array.isArray(node.anyOf) || !node.anyOf.length) refuse("anyOf must be a list of schemas");
      out.anyOf = node.anyOf.map((n, i) => walk(n, `${at}/anyOf/${i}`, depth + 1));
    }
    return out;
  };
  return walk(schema, "", 1);
}
