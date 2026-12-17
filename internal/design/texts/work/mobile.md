# A mobile board

Sinopia draws the phone round the page itself: the status bar, the browser's bars and the keyboard. The page takes the room
between them, so never write a phone's height or the room for a browser's bar as numbers.

- The screen's height is `100dvh` (`min-height: 100dvh` for a page, `height: 100dvh` for a screen that scrolls inside), not
  `844px` and not `100vh`. One block in the middle scrolls (`flex: 1; min-height: 0; overflow: auto`), the header and the
  foot do not.
- A button, a menu or a chat field at the foot is `position: sticky` or `fixed; bottom: 0` with
  `padding-bottom: calc(12px + env(safe-area-inset-bottom, 0px))`. On top and at the sides use `env(safe-area-inset-top)`,
  `-left`, `-right`. Sinopia puts the device's values in; leave no `34px` or `62px` of your own, the room would double.
- The keyboard comes up when a field is pressed and the page gets shorter: the field and the main button must stay in sight.
  Do not hide them behind `overflow: hidden` or place them by `top` from the screen's height. A field's text is 16px or
  more (iOS zooms otherwise); `inputmode="numeric|decimal|tel|email"` and `enterkeyhint` follow the field's meaning.
- What is pressed is at least 44×44px, nothing important is on hover only, and nothing hides under a sticky foot (padding at
  the end of the scrolling block).
- Check it: a phone with Safari's bar, with no browser (from the home screen), lying, and every field with the keyboard up.
