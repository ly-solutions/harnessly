// Why a file of the pane did not open or save, as the person can act on it: the raw answer («HTTP 502», «Failed to fetch»,
// «invalid zip data») says nothing to them. Pure but for the asking itself; the words and the buttons are file-failed.tsx.

export const FAULT = {
  /** No such file any more. */
  gone: 'gone',
  /** The rules of the workspace keep it closed. */
  denied: 'denied',
  tooBig: 'tooBig',
  /** The network did not carry the question or the answer. */
  link: 'link',
  /** The machine answered, but not with the file. */
  machine: 'machine',
  empty: 'empty',
  /** The bytes came whole and are not such a file, or not yet: the agent may still be writing it. */
  unreadable: 'unreadable',
} as const;
export type TFileFault = (typeof FAULT)[keyof typeof FAULT];

export class FileFault extends Error {
  constructor(readonly fault: TFileFault) {
    super(fault);
  }
}

export const faultOfStatus = (status: number): TFileFault => {
  if (status === 404 || status === 410) return FAULT.gone;
  if (status === 401 || status === 403) return FAULT.denied;
  if (status === 413) return FAULT.tooBig;
  if (status === 415 || status === 422) return FAULT.unreadable;
  return FAULT.machine;
};

/** What a failure of opening a file was: anything but a named fault comes from reading the bytes. */
export const faultOf = (failure: unknown): TFileFault =>
  failure instanceof FileFault ? failure.fault : FAULT.unreadable;

/** Asking again may cure it; a refusal and a size it would not change. */
export const curable = (fault: TFileFault): boolean => fault !== FAULT.denied && fault !== FAULT.tooBig;

/** The fault was on the way to the file, not in the file: the same bytes may go through a moment later. */
export const onTheWay = (fault: TFileFault): boolean => fault === FAULT.link || fault === FAULT.machine;

/** fetch whose failures are faults; one the caller stopped stays what it is. */
export const askFile = async (url: string, init: RequestInit = {}): Promise<Response> => {
  let res: Response;
  try {
    res = await fetch(url, { credentials: 'same-origin', ...init });
  } catch (failure) {
    if (init.signal?.aborted) throw failure;
    throw new FileFault(FAULT.link);
  }
  if (res.ok) return res;
  void res.body?.cancel().catch(() => undefined);
  throw new FileFault(faultOfStatus(res.status));
};

/** The whole file. One that breaks off on the way is the link's fault, not the file's. */
export const fileBytes = async (res: Response, signal?: AbortSignal): Promise<ArrayBuffer> => {
  try {
    return await res.arrayBuffer();
  } catch (failure) {
    if (signal?.aborted) throw failure;
    throw new FileFault(FAULT.link);
  }
};

const RANGE_OF_NOTHING = 416;

/** Why a view of the browser's own (a picture, a PDF's engine) did not take the file at an address: it says only that it
 *  did not, so the address is asked for its first byte. */
export const faultAt = async (src: string, signal?: AbortSignal): Promise<TFileFault> => {
  let res: Response;
  try {
    res = await fetch(src, { credentials: 'same-origin', headers: { Range: 'bytes=0-0' }, signal });
  } catch {
    return FAULT.link;
  }
  const { status, ok, headers } = res;
  void res.body?.cancel().catch(() => undefined);
  if (status === RANGE_OF_NOTHING || (ok && headers.get('content-length') === '0')) return FAULT.empty;
  return ok ? FAULT.unreadable : faultOfStatus(status);
};
