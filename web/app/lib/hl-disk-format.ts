/** Sizes and speeds of the Disk tab as a person reads them, in the page's language. */

/** `a/b` + `c` → `a/b/c`; an empty side is the root of the disk. */
export const joinDiskPath = (base: string, name: string): string => [base, name].filter(Boolean).join('/');
