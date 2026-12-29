import surface from './prints/surface.webp';
import tide from './prints/tide.webp';
import './print.css';

// Each model illustration occupies one quarter of the print sheet.
export default function OceanPrint({ plate }: { plate: number }) {
  return (
    <span className="ocean-print" aria-hidden="true">
      <img src={plate < 4 ? surface : tide} alt="" draggable={false} decoding="async"
        style={{ transform: 'translate(' + (plate % 2 ? '-75%' : '-25%') + ', ' +
          (plate % 4 >= 2 ? '-75%' : '-25%') + ')' }} />
    </span>
  );
}
