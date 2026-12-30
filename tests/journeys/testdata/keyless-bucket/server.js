// The keyless bucket binding journey's app (ADR-20261208152756). It uses
// the AWS SDK for JavaScript exactly as a customer would with no Gregale
// code: the S3 client takes its credentials, endpoint and region from the
// SDK's own defaults (AWS_CONTAINER_CREDENTIALS_FULL_URI,
// AWS_ENDPOINT_URL_S3, AWS_REGION), which a keyless binding sets. Only
// path-style addressing is configured, as the docs ask.
//
//   GET /            {keyless, stored_key, bucket}: what the binding delivered
//   GET /roundtrip?key=K&body=B
//                    puts B at K, reads it back: {body, access_key_prefix}
//   GET /object?key=K
//                    reads K without writing: {found, body}
//
// stored_key reports whether any GREGALE_S3_*_ACCESS_KEY_ID or
// *_SECRET_ACCESS_KEY variable is set, so the journey can check that a
// keyless binding delivers no key. access_key_prefix is the first four
// characters of the credential the SDK resolved (GRGW for a workload
// credential), never the key itself.

import http from "node:http";
import { S3Client, PutObjectCommand, GetObjectCommand } from "@aws-sdk/client-s3";

const port = Number(process.env.PORT || 8080);

function binding() {
  const uriKey = Object.keys(process.env).find((k) => k.startsWith("GREGALE_S3_") && k.endsWith("_CREDENTIALS_URI"));
  const prefix = uriKey ? uriKey.slice(0, -"_CREDENTIALS_URI".length) : "";
  const storedKey = Object.keys(process.env).some(
    (k) => k.startsWith("GREGALE_S3_") && (k.endsWith("_ACCESS_KEY_ID") || k.endsWith("_SECRET_ACCESS_KEY")),
  );
  return {
    keyless: Boolean(process.env.AWS_CONTAINER_CREDENTIALS_FULL_URI) && prefix !== "",
    stored_key: storedKey,
    bucket: prefix ? process.env[prefix + "_BUCKET"] || "" : "",
  };
}

function send(res, status, doc) {
  res.writeHead(status, { "content-type": "application/json" });
  res.end(JSON.stringify(doc));
}

async function roundtrip(key, body) {
  const { bucket } = binding();
  if (!bucket) return [409, { error: "no keyless bucket binding" }];
  const client = new S3Client({ forcePathStyle: true });
  try {
    await client.send(new PutObjectCommand({ Bucket: bucket, Key: key, Body: body }));
    const got = await client.send(new GetObjectCommand({ Bucket: bucket, Key: key }));
    const text = await got.Body.transformToString();
    const creds = await client.config.credentials();
    return [200, { body: text, access_key_prefix: String(creds.accessKeyId || "").slice(0, 4) }];
  } catch (err) {
    return [502, { error: err.name || "Error", status: err.$metadata?.httpStatusCode || 0 }];
  } finally {
    client.destroy();
  }
}

async function readObject(key) {
  const { bucket } = binding();
  if (!bucket) return [409, { error: "no keyless bucket binding" }];
  const client = new S3Client({ forcePathStyle: true });
  try {
    const got = await client.send(new GetObjectCommand({ Bucket: bucket, Key: key }));
    return [200, { found: true, body: await got.Body.transformToString() }];
  } catch (err) {
    if (err.name === "NoSuchKey") return [200, { found: false, body: "" }];
    return [502, { error: err.name || "Error", status: err.$metadata?.httpStatusCode || 0 }];
  } finally {
    client.destroy();
  }
}

http
  .createServer(async (req, res) => {
    const url = new URL(req.url, "http://localhost");
    if (url.pathname === "/") return send(res, 200, binding());
    if (url.pathname === "/roundtrip") {
      const [status, doc] = await roundtrip(url.searchParams.get("key") || "e2e/keyless.txt", url.searchParams.get("body") || "");
      return send(res, status, doc);
    }
    if (url.pathname === "/object") {
      const [status, doc] = await readObject(url.searchParams.get("key") || "");
      return send(res, status, doc);
    }
    send(res, 404, { error: "not found" });
  })
  .listen(port);
