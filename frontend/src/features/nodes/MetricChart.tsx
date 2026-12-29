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
  const height = 150;
  const padL = 44;
  const padR = 12;
  const padT = 10;
  const padB = 22;
  const innerW = width - padL - padR;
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
      return `M ${padL} ${y} L ${padL + innerW} ${y}`;
    }
    return points
      .map((pt, idx) => {
        const x = padL + (idx / (points.length - 1)) * innerW;
        const val = Math.max(0, Math.min(computedMax, accessor(pt)));
        const y = padT + innerH - (val / computedMax) * innerH;
        return `${idx === 0 ? "M" : "L"} ${x.toFixed(1)} ${y.toFixed(1)}`;
      })
      .join(" ");
  };

  const latest = points[points.length - 1];
  const gridTicks = [0, 0.5, 1];

  return (
    <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="text-13 font-semibold text-primary">{title}</span>
        <div className="flex flex-wrap items-center gap-3 text-11">
          {series.map((s) => (
            <span key={s.label} className="inline-flex items-center gap-1.5 text-secondary">
              <span className="h-2 w-2 rounded-full" style={{ backgroundColor: s.color }} />
              <span>{s.label}:</span>
              <span className="font-code font-medium text-primary">
                {latest ? formatValue(s.accessor(latest)) : "-"}
              </span>
            </span>
          ))}
        </div>
      </div>

      {points.length === 0 ? (
        <div className="h-[150px] flex items-center justify-center text-12 text-tertiary">
          {t("detail.waitingTelemetry")}
        </div>
      ) : (
        <svg viewBox={`0 0 ${width} ${height}`} className="w-full h-[150px]" preserveAspectRatio="none">
          {gridTicks.map((t) => {
            const y = padT + innerH - t * innerH;
            return (
              <g key={t}>
                <line
                  x1={padL}
                  y1={y}
                  x2={padL + innerW}
                  y2={y}
                  stroke="currentColor"
                  className="text-subtle"
                  strokeOpacity={0.35}
                  strokeDasharray={t === 0 ? undefined : "3 3"}
                />
                <text
                  x={padL - 6}
                  y={y + 4}
                  textAnchor="end"
                  className="fill-tertiary text-[10px]"
                  fontSize="10"
                >
                  {formatValue(computedMax * t)}
                </text>
              </g>
            );
          })}
          {series.map((s) => {
            const d = buildPath(s.accessor);
            const areaD = `${d} L ${padL + innerW} ${padT + innerH} L ${padL} ${padT + innerH} Z`;
            return (
              <g key={s.label}>
                <path d={areaD} fill={s.color} fillOpacity={0.1} />
                <path d={d} fill="none" stroke={s.color} strokeWidth={1.75} strokeLinejoin="round" />
              </g>
            );
          })}
        </svg>
      )}
    </div>
  );
}
