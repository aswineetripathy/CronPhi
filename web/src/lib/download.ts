// Downloads a file from an authenticated endpoint (the Authorization header can't ride on a plain link).
export async function downloadFile(url: string, auth: string | null, filename: string): Promise<void> {
  const res = await fetch(url, { headers: auth ? { Authorization: auth } : {} });
  if (!res.ok) throw new Error("Download failed");
  const blob = await res.blob();
  const href = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = href;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(href), 10_000);
}
