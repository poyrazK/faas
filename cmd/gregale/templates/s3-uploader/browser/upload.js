const fingerprintChunkBytes = 4 * 1024 * 1024;
const hex = (data) => Array.from(new Uint8Array(data), (value) => value.toString(16).padStart(2, "0")).join("");

async function fingerprintFile(file, contentType) {
  const hashes = [file.name, contentType, file.size];
  for (let offset = 0; offset < file.size; offset += fingerprintChunkBytes) {
    const chunk = await file.slice(offset, offset + fingerprintChunkBytes).arrayBuffer();
    hashes.push(hex(await crypto.subtle.digest("SHA-256", chunk)));
  }
  return hex(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(JSON.stringify(hashes))));
}

export async function uploadFile(file, { token, storage, update, send = fetch }) {
  if (!file?.size) throw new Error("Choose a nonempty file for this multipart example.");
  update(0, file.size, "Identifying the file…");
  const contentType = file.type || "application/octet-stream";
  const fingerprint = await fingerprintFile(file, contentType);
  const key = "browser/" + fingerprint;
  const cacheKey = "gregale-browser-upload:" + fingerprint;
  let id = storage.getItem(cacheKey);

  async function broker(action, params = {}) {
    const response = await send("./api", {
      method: "POST",
      headers: { Authorization: "Bearer " + token, "Content-Type": "application/json" },
      body: JSON.stringify({ action, fingerprint, id, ...params }),
      credentials: "omit",
      redirect: "error",
    });
    if (!response.ok) {
      const body = await response.json().catch(() => ({}));
      throw Object.assign(new Error(body.error || "The upload API returned " + response.status + "."), {
        status: response.status,
      });
    }
    return response.json();
  }

  let session;
  if (id) {
    try {
      session = await broker("session");
    } catch (err) {
      if (err.status !== 404) throw err;
    }
  }
  if (!session || session.state === "aborted" || session.state === "initiating" ||
      (session.state === "active" && Date.parse(session.expires_at) <= Date.now())) {
    session = await broker("start", { size: file.size, contentType });
  }
  validateSession(session, key, file.size);
  id = session.id;
  storage.setItem(cacheKey, id);
  if (session.state === "completed") {
    update(file.size, file.size, "Upload complete.");
    return session;
  }
  if (session.state.startsWith("completing")) {
    throw new Error("Gregale is verifying the previous completion request.");
  }
  if (session.state !== "active") throw new Error("Gregale reports upload state " + session.state + ".");

  const parts = await listParts(broker, session);
  const completed = [];
  let confirmedBytes = 0;
  for (const part of parts.values()) confirmedBytes += part.size_bytes;
  update(confirmedBytes, file.size, "Uploading missing parts…");
  for (let partNumber = 1; partNumber <= session.part_count; partNumber++) {
    const start = (partNumber - 1) * session.part_size_bytes;
    const end = Math.min(file.size, start + session.part_size_bytes);
    const known = parts.get(partNumber);
    let etag = known?.etag;
    if (!etag) {
      etag = await sendPart(send, await broker("sign", { part: partNumber }), file.slice(start, end));
      confirmedBytes += end - start;
      update(confirmedBytes, file.size, "Confirmed part " + partNumber + " of " + session.part_count + ".");
    }
    completed.push({ part_number: partNumber, etag });
  }

  update(file.size, file.size, "Completing the upload…");
  const result = await broker("complete", { parts: completed });
  validateSession(result, key, file.size);
  if (result.id !== id || result.state !== "completed") throw new Error("Gregale is still verifying completion.");
  return result;
}

function validateSession(session, key, size) {
  if (session?.key !== key || session.size_bytes !== size ||
      typeof session.id !== "string" || typeof session.state !== "string" ||
      !Number.isSafeInteger(session.part_size_bytes) || session.part_size_bytes < 1 ||
      session.part_count !== Math.ceil(size / session.part_size_bytes) || session.part_count > 10_000) {
    throw new Error("Gregale returned an invalid upload session.");
  }
}

async function listParts(broker, session) {
  let marker = 0;
  const parts = new Map();
  do {
    const page = await broker("parts", { marker });
    if (!Array.isArray(page.items)) throw new Error("Gregale returned an invalid part list.");
    let previous = marker;
    for (const part of page.items) {
      const number = part.part_number;
      const size = Math.min(session.part_size_bytes, session.size_bytes - (number - 1) * session.part_size_bytes);
      if (!Number.isInteger(number) || number <= previous || number > session.part_count ||
          part.size_bytes !== size || typeof part.etag !== "string" || !part.etag) {
        throw new Error("Gregale returned an invalid upload part.");
      }
      parts.set(number, part);
      previous = number;
    }
    marker = page.next_part_number_marker || 0;
    if (marker && (!Number.isInteger(marker) || marker !== previous || page.items.length === 0 || marker >= session.part_count)) {
      throw new Error("Gregale returned an invalid part cursor.");
    }
  } while (marker);
  return parts;
}

async function sendPart(send, signed, body) {
  const url = new URL(signed.url);
  if (url.protocol !== "https:" || url.username || url.password || signed.method !== "PUT") {
    throw new Error("Gregale returned an invalid signed part URL.");
  }
  const headers = new Headers(signed.headers);
  // The browser computes the exact length of the Blob and controls the header.
  if (headers.has("Content-Length") && headers.get("Content-Length") !== String(body.size)) {
    throw new Error("The signed part length differs from the file slice.");
  }
  headers.delete("Content-Length");
  const response = await send(url, {
    method: "PUT", headers, body, credentials: "omit", redirect: "error",
  });
  if (!response.ok) throw new Error("The signed upload returned " + response.status + ".");
  const etag = response.headers.get("ETag");
  if (!etag) throw new Error("The browser could not read ETag. Expose ETag in the bucket CORS rule.");
  return etag;
}
