import { memo, useId } from 'react';

// Two interleaved families of contour lines. Keep the curves static and move
// their groups together so no canvas, animation loop or layout pass is needed.
const contours = Array.from({ length: 28 }, (_, i) => {
  const t = i / 27;
  const crest = 126 - t * 74;
  return 'M-24 ' + (112 + t * 12)
    + ' C52 ' + (105 - t * 47) + ' 102 ' + (15 + t * 118) + ' 181 ' + (86 + t * 20)
    + ' S305 ' + (165 - t * 182) + ' 382 ' + (69 + t * 39)
    + ' S489 ' + crest + ' 568 ' + (48 + t * 33);
});

export const Tide = memo(function Tide() {
  const id = useId();
  return <svg className="compose-tide" viewBox="0 0 520 165" fill="none" aria-hidden="true">
    <defs>
      <linearGradient id={id}>
        <stop stopColor="currentColor" stopOpacity="0"/>
        <stop offset=".23" stopColor="currentColor" stopOpacity=".48"/>
        <stop offset=".69" stopColor="currentColor"/>
        <stop offset="1" stopColor="currentColor" stopOpacity="0"/>
      </linearGradient>
    </defs>
    <circle cx="326" cy="73" r="67" stroke="currentColor" strokeWidth=".75" strokeOpacity=".19" strokeDasharray="1 4"/>
    <circle cx="326" cy="73" r="52" stroke="currentColor" strokeOpacity=".18" strokeWidth=".75"/>
    <circle cx="326" cy="57" r="19" fill="var(--pg-accent)" fillOpacity=".9"/>
    <g stroke={'url(#'+id+')'} strokeWidth=".75" strokeOpacity=".55">
      {contours.map(d=><path d={d} key={d}/>)}
    </g>
    <g stroke={'url(#'+id+')'} strokeWidth=".65" strokeOpacity=".24" transform="translate(0 13)">
      {contours.filter((_,i)=> i%2===0).map(d=><path d={d} key={d}/>)}
    </g>
  </svg>;
});
