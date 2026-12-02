/** The original string is kept for navigation; the parsed URL is only for validation and display. */
export const deviceSiteOf = (address: string | null): URL | null => {
  if (!address || !/^https?:\/\//i.test(address) || /[\p{Cc}\s]/u.test(address)) return null;
  try {
    const url = new URL(address);
    return url.hostname && !url.username && !url.password ? url : null;
  } catch {
    return null;
  }
};
