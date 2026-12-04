// The brand character mark and display names for the proactive agent (Metis Sense).
// Drawn inline as a layered SVG so CSS animations can blink the eyes, shift the gaze,
// and wiggle the mismatched hybrid ears without layout cost.

export const METIS_NAME = 'Metis';
export const METIS_SECOND = 'Sense';
export const METIS_FULL_NAME = `${METIS_NAME} ${METIS_SECOND}`;
export const METIS_RU_NAME = 'Метис';

interface IMetisMarkProps {
  className?: string;
}

const MetisMark = ({ className }: IMetisMarkProps) => (
  <svg
    className={className ? `hx-metis-mark ${className}` : 'hx-metis-mark'}
    viewBox="0 0 64 64"
    fill="none"
    aria-hidden="true"
  >
    {/* Pointed cobalt ear (right) — perks up on hover and idle twitches */}
    <g className="hx-metis__ear-right">
      <path
        className="hx-metis__accent"
        d="M39.5 18.2C44.8 13.6 50.8 9.9 54.1 9.2C55.4 8.9 56.1 9.8 55.8 11.2C54.6 16.5 52.2 23.6 48.2 28.4Z"
      />
    </g>

    {/* Floppy dark ear (left) — sways gently in counter-motion */}
    <g className="hx-metis__ear-left">
      <path
        className="hx-metis__body"
        d="M28.6 18.8C23.5 14.5 14.8 15.8 10.6 23.1C7.6 28.4 7.5 34.4 10.9 35.8C14.1 37.1 17.2 33.4 19.6 27.9C20.9 24.9 22.3 23.5 24.4 22.9Z"
      />
    </g>

    {/* Main rounded silhouette */}
    <path
      className="hx-metis__body"
      d="M19.8 25.4C22.4 18.2 28.7 15.5 35.4 16.2C43.9 17.1 50.1 24.4 51.3 35.2C52.4 45.2 49.6 54.4 41.2 56.3C36.6 57.3 26.8 57.3 21.8 56.4C15.1 55.2 13.1 48.6 15.3 39.2C16.6 33.6 18.3 29.5 19.8 25.4Z"
    />

    {/* Left eye (slightly larger, tilted) */}
    <g className="hx-metis__eye hx-metis__eye--l">
      <ellipse
        className="hx-metis__sclera"
        cx="28.8"
        cy="31.2"
        rx="6.1"
        ry="7.7"
        transform="rotate(-9 28.8 31.2)"
      />
      <circle className="hx-metis__pupil" cx="32.2" cy="32.5" r="2.25" />
    </g>

    {/* Right eye (slightly smaller, asymmetrical) */}
    <g className="hx-metis__eye hx-metis__eye--r">
      <ellipse
        className="hx-metis__sclera"
        cx="41.8"
        cy="32.8"
        rx="4.4"
        ry="6.0"
        transform="rotate(11 41.8 32.8)"
      />
      <circle className="hx-metis__pupil" cx="39.4" cy="33.4" r="1.9" />
    </g>
  </svg>
);

export default MetisMark;
