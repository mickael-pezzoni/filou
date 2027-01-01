#!/usr/bin/env node
// Publie une version sur le store. À copier dans store/publier.mjs du repo.
//   node store/publier.mjs --version v1.2.3 [--fichiers dist]
// Variables : STORE_URL, STORE_KEY. Aucune dépendance, Node 20 ou plus.
import { createHash } from "node:crypto";
import { existsSync, readFileSync } from "node:fs";
import { basename, join } from "node:path";
import { parseArgs } from "node:util";

const fail = (message) => {
  console.error(`::error::${message}`);
  process.exit(1);
};

const { values: args } = parseArgs({ options: { version: { type: "string" }, fichiers: { type: "string", default: "dist" } } });
const { STORE_URL: url, STORE_KEY: key } = process.env;
if (!url || !key) fail("STORE_URL et STORE_KEY sont obligatoires.");
if (!args.version) fail("Indique la version : --version v1.2.3");
const version = args.version.replace(/^v/, "");

if (!existsSync("store.json")) fail("store.json est introuvable à la racine du repo.");
let store;
try {
  store = JSON.parse(readFileSync("store.json", "utf8"));
} catch (e) {
  fail(`store.json est illisible : ${e.message}`);
}

const load = (path) => {
  if (!existsSync(path)) fail(`Fichier introuvable : ${path}`);
  const data = readFileSync(path);
  return { data, entry: { name: basename(path), size: data.length, sha256: createHash("sha256").update(data).digest("hex") } };
};
const names = [...new Set((store.cibles ?? []).map((t) => t.fichier).filter(Boolean))];
const files = names.map((n) => load(join(args.fichiers, n)));
const images = (store.captures ?? []).map(load);

// GitHub Actions dit si le repo est privé. Sans certitude, le store le traite comme privé.
const event = process.env.GITHUB_EVENT_PATH && existsSync(process.env.GITHUB_EVENT_PATH)
  ? JSON.parse(readFileSync(process.env.GITHUB_EVENT_PATH, "utf8"))
  : {};
const notes = `store/notes/${version}.md`;

async function send(method, path, body, headers) {
  for (let attempt = 1; ; attempt++) {
    let res;
    try {
      res = await fetch(new URL(`/api/projets/${store.id}${path}`, url), {
        method,
        body,
        headers: { Authorization: `Bearer ${key}`, ...headers },
      });
    } catch (e) {
      if (attempt === 3) fail(`Le store ne répond pas : ${e.message}`);
    }
    if (res?.ok) return res.json();
    if (res && (res.status < 500 || attempt === 3)) {
      const text = await res.text();
      let message = text.slice(0, 200);
      try {
        message = JSON.parse(text).erreur ?? message;
      } catch {}
      fail(`${res.status} : ${message}`);
    }
    await new Promise((r) => setTimeout(r, attempt * 2000));
  }
}

for (const { data, entry } of [...files, ...images]) {
  await send("PUT", `/fichiers/${entry.sha256}/${encodeURIComponent(entry.name)}`, data, { "Content-Type": "application/octet-stream" });
  console.log(`Envoyé : ${entry.name}`);
}
const result = await send(
  "POST",
  `/versions/${encodeURIComponent(version)}`,
  JSON.stringify({
    store,
    presentation: store.presentation ? load(store.presentation).data.toString("utf8") : "",
    notes: existsSync(notes) ? readFileSync(notes, "utf8") : "",
    files: files.map((f) => f.entry),
    images: images.map((i) => i.entry),
    repo: process.env.GITHUB_REPOSITORY,
    repoPrivate: event.repository?.private !== false,
  }),
  { "Content-Type": "application/json" },
);
console.log(`${store.nom} ${version} est publié${result.visible ? ` : ${result.adresse}` : ", mais le projet est masqué."}`);
