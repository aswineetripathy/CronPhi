// Service worker for the guest PWA (PRD 5.6): menu, images and app shell stay viewable on weak
// Wi-Fi. Orders and every other API call always go to the network, so nothing is ever queued or
// answered offline by mistake.
const VERSION = "v1";
const SHELL = `shell-${VERSION}`;
const RUNTIME = `runtime-${VERSION}`;
const SHELL_URLS = ["/", "/index.html", "/manifest.webmanifest", "/icon.svg", "/icon-192.png", "/icon-512.png"];

self.addEventListener("install", (event) => {
  event.waitUntil(caches.open(SHELL).then((c) => c.addAll(SHELL_URLS)).then(() => self.skipWaiting()));
});

self.addEventListener("activate", (event) => {
  event.waitUntil(
    caches
      .keys()
      .then((keys) => Promise.all(keys.filter((k) => k !== SHELL && k !== RUNTIME).map((k) => caches.delete(k))))
      .then(() => self.clients.claim()),
  );
});

async function networkFirst(request, fallbackURL) {
  const cache = await caches.open(RUNTIME);
  try {
    const res = await fetch(request);
    if (res.ok) cache.put(fallbackURL ?? request, res.clone());
    return res;
  } catch (err) {
    const hit = (await cache.match(fallbackURL ?? request)) ?? (fallbackURL ? await caches.match(fallbackURL) : undefined);
    if (hit) return hit;
    throw err;
  }
}

async function cacheFirst(request) {
  const hit = await caches.match(request);
  if (hit) return hit;
  const res = await fetch(request);
  if (res.ok || res.type === "opaque") (await caches.open(RUNTIME)).put(request, res.clone());
  return res;
}

async function staleWhileRevalidate(request) {
  const cache = await caches.open(RUNTIME);
  const hit = await cache.match(request);
  const fresh = fetch(request)
    .then((res) => {
      if (res.ok || res.type === "opaque") cache.put(request, res.clone());
      return res;
    })
    .catch(() => hit);
  return hit ?? fresh;
}

self.addEventListener("fetch", (event) => {
  const req = event.request;
  if (req.method !== "GET") return; // orders, PINs, etc.: network only
  const url = new URL(req.url);

  if (req.mode === "navigate") {
    event.respondWith(networkFirst(req, "/index.html"));
    return;
  }
  if (url.origin === self.location.origin) {
    if (url.pathname === "/api/v1/menu") {
      event.respondWith(networkFirst(req)); // last known menu when offline
      return;
    }
    if (url.pathname.startsWith("/api/") || url.pathname === "/ws") return;
    if (url.pathname.startsWith("/assets/")) {
      event.respondWith(cacheFirst(req)); // content-hashed, immutable
      return;
    }
  }
  if (req.destination === "image") {
    event.respondWith(staleWhileRevalidate(req)); // dish photos, possibly on a CDN
  }
});
