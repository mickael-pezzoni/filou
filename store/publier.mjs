#!/usr/bin/env node
// Publie une version sur le store. À copier dans store/publier.mjs du repo.
//   node store/publier.mjs --version v1.2.3 [--fichiers dist]
// Variables : STORE_URL, STORE_KEY. Aucune dépendance, Node 20 ou plus.
import { createHash } from "node:crypto";
import { existsSync, readdirSync, readFileSync, statSync } from "node:fs";
import { basename, dirname, join, posix, relative, sep } from "node:path";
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
// La documentation : toutes les pages Markdown d'un dossier, et leurs images prises dans le repo.
const pages = [];
const docImages = new Map();
if (store.documentation) {
  const root = store.documentation;
  if (!existsSync(root) || !statSync(root).isDirectory()) fail(`documentation doit être un dossier : ${root}`);
  // README ou index d'abord, puis l'ordre des noms : 2-usage.md passe avant 10-aide.md.
  const rank = (name) => (/^(readme|index)\.md$/i.test(name) ? 0 : 1);
  const walk = (dir) =>
    readdirSync(dir, { withFileTypes: true })
      .filter((e) => !e.name.startsWith("."))
      .sort((a, b) => rank(a.name) - rank(b.name) || a.name.localeCompare(b.name, "fr", { numeric: true }))
      .flatMap((e) => (e.isDirectory() ? walk(join(dir, e.name)) : e.isFile() && /\.md$/i.test(e.name) ? [join(dir, e.name)] : []));
  const seen = (path) => relative(root, path).split(sep).join("/");
  for (const path of walk(root)) {
    const texte = readFileSync(path, "utf8");
    pages.push({ chemin: seen(path).replace(/\.md$/i, ""), texte });
    for (const [, angle, bare] of texte.matchAll(/!\[[^\]]*\]\(\s*(?:<([^>]+)>|([^)\s]+))/g)) {
      const href = angle ?? bare;
      if (/^([a-z][a-z0-9+.-]*:|\/)/i.test(href)) continue;
      let file;
      try {
        file = join(dirname(path), decodeURIComponent(href.split(/[?#]/)[0]));
      } catch {
        continue;
      }
      const chemin = posix.normalize(seen(file));
      if (docImages.has(chemin) || relative(".", file).startsWith("..") || !/\.(png|jpe?g|webp|gif|svg)$/i.test(file)) continue;
      if (!existsSync(file)) {
        console.log(`::warning::${path} : image introuvable, ${href}`);
        continue;
      }
      const { data, entry } = load(file);
      const name = entry.name.normalize("NFD").replace(/[^A-Za-z0-9._+-]/g, "-").replace(/^[^A-Za-z0-9]+/, "").slice(-100);
      docImages.set(chemin, { data, entry: { ...entry, name: /^[A-Za-z0-9]/.test(name) && name.includes(".") ? name : `image.${name.split(".").pop()}`, chemin } });
    }
  }
  if (!pages.length) fail(`Aucune page .md dans ${root}`);
}
const text = (path) => (path ? load(path).data.toString("utf8") : "");
const names = [...new Set((store.cibles ?? []).map((t) => t.fichier).filter(Boolean))];
const files = names.map((n) => load(join(args.fichiers, n)));
const images = (store.captures ?? []).map((c) => {
  const { fichier, os } = typeof c === "string" ? { fichier: c } : c;
  const { data, entry } = load(fichier);
  return { data, entry: { ...entry, os } };
});
const logo = store.logo && load(store.logo);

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

for (const { data, entry } of [...files, ...images, ...docImages.values(), ...(logo ? [logo] : [])]) {
  await send("PUT", `/fichiers/${entry.sha256}/${encodeURIComponent(entry.name)}`, data, { "Content-Type": "application/octet-stream" });
  console.log(`Envoyé : ${entry.name}`);
}
const result = await send(
  "POST",
  `/versions/${encodeURIComponent(version)}`,
  JSON.stringify({
    store,
    presentation: text(store.presentation),
    pages,
    imagesPages: [...docImages.values()].map((i) => i.entry),
    notes: existsSync(notes) ? readFileSync(notes, "utf8") : "",
    files: files.map((f) => f.entry),
    images: images.map((i) => i.entry),
    logo: logo?.entry,
    repo: process.env.GITHUB_REPOSITORY,
    repoPrivate: event.repository?.private !== false,
  }),
  { "Content-Type": "application/json" },
);
console.log(`${store.nom} ${version} est publié${result.visible ? ` : ${result.adresse}` : ", mais le projet est masqué."}`);
