const Wave = ({ peaks, played }: { peaks: number[] | null; played?: boolean }) => (
  <svg
    className="hx-media__wave"
    data-played={played ? 'true' : undefined}
    viewBox={`0 0 ${peaks?.length ?? 1} 40`}
    preserveAspectRatio="none"
    aria-hidden="true"
  >
    {peaks?.map((peak, bar) => {
      const height = Math.max(1.5, peak * 38);
      return <rect key={bar} x={bar + 0.15} y={20 - height / 2} width={0.7} height={height} rx={0.3} />;
    })}
  </svg>
);

export default Wave;
