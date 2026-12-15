// The buttons over the pictures of a page: the person puts them away with their cross, for every design, in this browser.
// What they do is in the menu of the right click, which also brings them back.
const KEY = 'hx-image-tips';

export const readImageTips = (): boolean => {
  try {
    return localStorage.getItem(KEY) !== 'off';
  } catch {
    return true;
  }
};

export const keepImageTips = (on: boolean): void => {
  try {
    if (on) localStorage.removeItem(KEY);
    else localStorage.setItem(KEY, 'off');
  } catch {
    // Private mode or full storage: the choice holds for this page.
  }
};
