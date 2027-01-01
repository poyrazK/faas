// Answers what the volume holds, and whether this function can change it.
import { readFileSync, writeFileSync } from "node:fs";

export async function handler() {
  let write = "allowed";
  try {
    writeFileSync("/data/from-function.txt", "no");
  } catch (err) {
    write = err.code;
  }
  return { status: 200, body: { probe: "gregale-e2e-volume", value: readFileSync("/data/value.txt", "utf8").trim(), write } };
}
