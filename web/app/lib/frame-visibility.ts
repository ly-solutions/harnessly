/** Whether the browser's tab is hidden: background work waits then. */
export const isPageHidden = () => typeof document !== 'undefined' && document.visibilityState === 'hidden';
