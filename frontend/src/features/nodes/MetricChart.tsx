import { useTranslation } from "react-i18next";
import type { NodeMetricPoint } from "../../types/api";

interface SeriesSpec {
  label: string;
  color: string;
  accessor: (pt: NodeMetricPoint) => number;
}

export function MetricChart({
  title,
  points,
  series,
  maxValue,
  formatValue,
}: {
  title: string;
  points: NodeMetricPoint[];
  series: SeriesSpec[];
  maxValue?: number;
  formatValue: (v: number) => string;
}) {
  const { t } = useTranslation("nodes");
  const width = 560;
  const height = 140;
  const padT = 8;
  const padB = 8;
  const innerW = width;
  const innerH = height - padT - padB;

  const computedMax =
    maxValue ??
    Math.max(
      1,
      ...points.flatMap((p) => series.map((s) => Math.max(0, s.accessor(p))))
    );

  const buildPath = (accessor: (pt: NodeMetricPoint) => number) => {
    if (points.length === 0) return "";
    if (points.length === 1) {
      const y = padT + innerH - (Math.max(0, accessor(points[0])) / computedMax) * innerH;
      return `M 0 ${y} L ${innerW} ${y}`;
    }
    return points
      .map((pt, idx) => {
        const x = (idx / (points.length - 1)) * innerW;
        const val = Math.max(0, Math.min(computedMax, accessor(pt)));
        const y = padT + innerH - (val / computedMax) * innerH;
        return `${idx === 0 ? "M" : "L"} ${x.toFixed(1)} ${y.toFixed(1)}`;
      })
      .join(" ");
  };

  const latest = points[points.length - 1];
  const gridTicks = [0, 0.5, 1];

  return (
    <div className="rounded-xl border border-subtle bg-surface-1 p-3.5 sm:p-4 space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1.5">
        <span className="text-13 font-semibold text-primary">{title}</span>
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-11">
          {series.map((s) => (
            <span key={s.label} className="inline-flex items-center gap-1.5 text-secondary whitespace-nowrap">
              <span className="h-2 w-2 rounded-full shrink-0" style={{ backgroundColor: s.color }} />
              <span>{s.label}:</span>
              <span className="font-code font-medium text-primary tabular-nums">
                {latest ? formatValue(s.accessor(latest)) : "-"}
              </span>
            </span>
          ))}
        </div>
      </div>

      {points.length === 0 ? (
        <div className="h-[140px] flex items-center justify-center text-12 text-tertiary">
          {t("detail.waitingTelemetry")}
        </div>
      ) : (
        <div className="flex items-stretch gap-2 h-[140px]">
          <div
            aria-hidden="true"
            className="flex flex-col justify-between text-right text-10 font-code text-tertiary leading-none shrink-0 min-w-[3.25rem] py-1 tabular-nums"
          >
            {[...gridTicks].reverse().map((tick) => (
              <span key={tick} className="whitespace-nowrap">
                {formatValue(computedMax * tick)}
              </span>
            ))}
          </div>
          <svg
            viewBox={`0 0 ${width} ${height}`}
            className="flex-1 min-w-0 h-full overflow-hidden"
            preserveAspectRatio="none"
          >
            {gridTicks.map((tick) => {
              const y = padT + innerH - tick * innerH;
              return (
                <line
                  key={tick}
                  x1={0}
                  y1={y}
                  x2={width}
                  y2={y}
                  stroke="currentColor"
                  className="text-subtle"
                  strokeOpacity={0.35}
                  strokeDasharray={tick === 0 ? undefined : "3 3"}
                  vectorEffect="non-scaling-stroke"
                />
              );
            })}
            {series.map((s) => {
              const d = buildPath(s.accessor);
              const areaD = `${d} L ${width} ${padT + innerH} L 0 ${padT + innerH} Z`;
              return (
                <g key={s.label}>
                  <path d={areaD} fill={s.color} fillOpacity={0.1} />
                  <path
                    d={d}
                    fill="none"
                    stroke={s.color}
                    strokeWidth={1.75}
                    strokeLinejoin="round"
                    vectorEffect="non-scaling-stroke"
                  />
                </g>
              );
            })}
          </svg>
        </div>
      )}
    </div>
  );
}
