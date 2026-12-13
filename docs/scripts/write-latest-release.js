#!/usr/bin/env node
"use strict";

/**
 * Write docs/data/latest-release.json (and optionally refresh the embedded
 * fallback in docs/index.html) from a published GitHub Release.
 *
 * Env:
 *   GITHUB_TOKEN / GH_TOKEN  required for private rate limits; public works without
 *   GITHUB_REPOSITORY        owner/repo (default: dogego-org/dogego)
 *   RELEASE_TAG              tag name (default: latest non-draft release)
 *   UPDATE_EMBEDDED=1        also rewrite #release-fallback-data in docs/index.html
 */
const fs = require("fs");
const path = require("path");
const https = require("https");

const siteRoot = path.join(__dirname, "..");
const outPath = path.join(siteRoot, "data", "latest-release.json");
const indexPath = path.join(siteRoot, "index.html");

const repo = process.env.GITHUB_REPOSITORY || "dogego-org/dogego";
const tag = (process.env.RELEASE_TAG || "").trim();
const token = process.env.GITHUB_TOKEN || process.env.GH_TOKEN || "";

function getJSON(urlPath) {
  const headers = {
    Accept: "application/vnd.github+json",
    "User-Agent": "dogego-write-latest-release",
  };
  if (token) headers.Authorization = "Bearer " + token;
  return new Promise((resolve, reject) => {
    const req = https.request(
      {
        hostname: "api.github.com",
        path: urlPath,
        method: "GET",
        headers,
      },
      (res) => {
        let body = "";
        res.on("data", (c) => (body += c));
        res.on("end", () => {
          if (res.statusCode && res.statusCode >= 400) {
            reject(new Error(urlPath + " -> HTTP " + res.statusCode + ": " + body.slice(0, 300)));
            return;
          }
          try {
            resolve(JSON.parse(body));
          } catch (e) {
            reject(e);
          }
        });
      }
    );
    req.on("error", reject);
    req.end();
  });
}

function normalizeSemver(v) {
  v = String(v || "")
    .trim()
    .toLowerCase()
    .replace(/^v/, "");
  const dash = v.indexOf("-");
  if (dash >= 0) v = v.slice(0, dash);
  const plus = v.indexOf("+");
  if (plus >= 0) v = v.slice(0, plus);
  return v;
}

function digestFromAsset(asset) {
  if (!asset) return "";
  const d = String(asset.digest || "").trim();
  if (!d) return "";
  const m = /^sha256:([a-fA-F0-9]{64})$/.exec(d);
  if (m) return m[1].toLowerCase();
  if (/^[a-fA-F0-9]{64}$/.test(d)) return d.toLowerCase();
  return "";
}

function platformChecksums(assets) {
  const out = {};
  const map = [
    { key: "windows-setup-x64", re: /^dogego-.+-setup-x64\.exe$/i },
    { key: "windows-setup-arm64", re: /^dogego-.+-setup-arm64\.exe$/i },
    { key: "windows-exe-amd64", re: /^dogego-windows-amd64\.exe$/i },
    { key: "windows-exe-arm64", re: /^dogego-windows-arm64\.exe$/i },
    { key: "macos-dmg-amd64", re: /^dogego-.+-mac-amd64\.dmg$/i },
    { key: "macos-dmg-arm64", re: /^dogego-.+-mac-arm64\.dmg$/i },
    { key: "linux-appimage-amd64", re: /^dogego-.+-x86_64\.appimage$/i },
    { key: "linux-appimage-arm64", re: /^dogego-.+-aarch64\.appimage$/i },
  ];
  for (const m of map) {
    const a = (assets || []).find((x) => x.name && m.re.test(x.name));
    const dig = digestFromAsset(a);
    if (dig) out[m.key] = dig;
  }
  return out;
}

function toFallback(rel, owner, name) {
  const assets = (rel.assets || []).map((a) => ({
    name: a.name,
    browser_download_url: a.browser_download_url,
    size: a.size,
    digest: a.digest || undefined,
  }));
  return {
    manifestVersion: 1,
    generatedAt: new Date().toISOString(),
    release: {
      tag: rel.tag_name,
      version: normalizeSemver(rel.tag_name),
      name: rel.name || rel.tag_name,
      body: typeof rel.body === "string" ? rel.body : "",
      htmlUrl: rel.html_url,
      owner: owner,
      repo: name,
      sourceLabel: owner + "/" + name,
      prerelease: !!rel.prerelease,
      publishedAt: rel.published_at || "",
      assets: assets,
      checksums: platformChecksums(rel.assets),
    },
  };
}

function patchEmbedded(indexHtml, payload) {
  const re = /<script type="application\/json" id="release-fallback-data">[\s\S]*?<\/script>/;
  if (!re.test(indexHtml)) {
    throw new Error("docs/index.html missing #release-fallback-data");
  }
  const block =
    '<script type="application/json" id="release-fallback-data">\n' +
    JSON.stringify(payload, null, 2) +
    "\n  </script>";
  return indexHtml.replace(re, block);
}

(async () => {
  const [owner, name] = repo.split("/");
  if (!owner || !name) throw new Error("bad GITHUB_REPOSITORY: " + repo);

  let rel;
  if (tag) {
    rel = await getJSON("/repos/" + repo + "/releases/tags/" + encodeURIComponent(tag));
  } else {
    const list = await getJSON("/repos/" + repo + "/releases?per_page=20");
    rel = (list || []).find((r) => r && !r.draft);
    if (!rel) throw new Error("no published release on " + repo);
  }

  const payload = toFallback(rel, owner, name);
  fs.mkdirSync(path.dirname(outPath), { recursive: true });
  fs.writeFileSync(outPath, JSON.stringify(payload, null, 2) + "\n");
  console.log("wrote", path.relative(path.join(siteRoot, ".."), outPath), "tag", payload.release.tag);

  if (process.env.UPDATE_EMBEDDED === "1") {
    const html = fs.readFileSync(indexPath, "utf8");
    fs.writeFileSync(indexPath, patchEmbedded(html, payload));
    console.log("updated embedded fallback in docs/index.html");
  }
})().catch((err) => {
  console.error(err.stack || err.message || err);
  process.exit(1);
});
