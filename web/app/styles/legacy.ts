// The old interface's stylesheets. Nothing of the new interface's first screen draws their classes, so they come with
// the parts that do (the legacy pane and screens, the sign-in and the docs page) instead of with the page: on a phone
// 400 KB less CSS to parse at start, and fewer rules to match on every change of the page.
import '@/styles/hl.css';
import '@/styles/hl-links.css';
import '@/styles/hl-stats.css';
import '@/styles/hl-ui.css';
import '@/styles/hl-launch.css';
import '@/styles/hl-economics.css';
import '@/styles/hl-pane.css';
import '@/styles/hl-devtools.css';
import '@/styles/hl-share.css';
import '@/styles/hl-sidebar.css';
import '@/styles/hl-composer.css';
import '@/styles/hl-text-annotation.css';
import '@/styles/hl-docs.css';
import '@/styles/hl-gallery.css';
import '@/styles/hl-timeline-items.css';
