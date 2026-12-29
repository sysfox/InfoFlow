import { useRef } from "react";
import { Link } from "react-router-dom";
import { useTranslation } from "react-i18next";
import {
  ArrowDownToLine,
  Copy,
  Download,
  FlipHorizontal2,
  LayoutGrid,
  Move,
  Printer,
  Redo2,
  RotateCw,
  Scaling,
  Send,
  Settings2,
  Scissors,
  SlidersHorizontal,
  Square,
  Trash2,
  Undo2,
  Upload,
} from "lucide-react";
import { Button, cn } from "../../components/ui";
import type { ComputeSlicerNodeDTO, SlicerWorkerDTO, TransformMode } from "./engine/types";

interface SlicerTopBarProps {
  wsId: string;
  linkedPrinterId?: string;
  mobilePanelOpen?: boolean;
  onToggleMobilePanel?: () => void;
  mode: "prepare" | "preview";
  onModeChange: (m: "prepare" | "preview") => void;
  transformMode: TransformMode;
  onTransformModeChange: (m: TransformMode) => void;
  hasSelection: boolean;
  canUndo: boolean;
  canRedo: boolean;
  showOverhangs: boolean;
  onToggleOverhangs: () => void;
  onImportFiles: (files: File[]) => void;
  onMirrorX: () => void;
  onClone: () => void;
  onDelete: () => void;
  onArrange: () => void;
  onUndo: () => void;
  onRedo: () => void;
  workers: SlicerWorkerDTO[];
  computeNodes: ComputeSlicerNodeDTO[];
  activeEngineId: string;
  onEngineChange: (id: string) => void;
  onManageWorkers: () => void;
  isSlicing: boolean;
  isImporting?: boolean;
  hasSlice: boolean;
  hasObjects: boolean;
  onSlice: () => void;
  onCancelSlice: () => void;
  onExport: () => void;
  onSendToPrinter: () => void;
}

export function SlicerTopBar(props: SlicerTopBarProps) {
  const { t } = useTranslation("slicer");
  const fileInputRef = useRef<HTMLInputElement>(null);

  const transformTools: Array<{ id: TransformMode; icon: typeof Move; label: string; key: string }> = [
    { id: "translate", icon: Move, label: t("toolbar.move"), key: "M" },
    { id: "rotate", icon: RotateCw, label: t("toolbar.rotate"), key: "R" },
    { id: "scale", icon: Scaling, label: t("toolbar.scale"), key: "S" },
    { id: "lay_on_face", icon: ArrowDownToLine, label: t("toolbar.layOnFace"), key: "F" },
  ];

  const externalWorkers = props.workers.filter((w) => w.enabled);

  return (
    <div className="flex flex-wrap xl:flex-nowrap items-center justify-between gap-x-2 gap-y-1.5 border-b border-subtle bg-surface-1 px-2 sm:px-3 py-1.5 shrink-0">
      {/* Row 1 Left: Mobile panel toggle + Mode switcher */}
      <div className="order-1 flex items-center gap-1.5 shrink-0">
        {props.onToggleMobilePanel && (
          <button
            type="button"
            onClick={props.onToggleMobilePanel}
            aria-label={t("toolbar.togglePanel")}
            aria-expanded={Boolean(props.mobilePanelOpen)}
            title={t("toolbar.togglePanel")}
            className={cn(
              "if-touch-target lg:hidden inline-flex h-9 w-9 items-center justify-center rounded-md border transition-colors shrink-0",
              props.mobilePanelOpen
                ? "border-accent-primary bg-accent-subtle text-accent-primary"
                : "border-subtle bg-layer-1 text-secondary hover:text-primary"
            )}
          >
            <SlidersHorizontal className="h-4 w-4" />
          </button>
        )}
        <div className="inline-flex rounded-md border border-subtle bg-layer-1 p-0.5">
          <button
            type="button"
            onClick={() => props.onModeChange("prepare")}
            className={cn(
              "h-8 sm:h-7 px-2.5 sm:px-3 text-12 font-medium rounded-[5px] transition-colors whitespace-nowrap",
              props.mode === "prepare" ? "bg-surface-1 text-primary shadow-raised-100" : "text-tertiary hover:text-primary"
            )}
          >
            {t("modes.prepare")}
          </button>
          <button
            type="button"
            onClick={() => props.onModeChange("preview")}
            className={cn(
              "h-8 sm:h-7 px-2.5 sm:px-3 text-12 font-medium rounded-[5px] transition-colors whitespace-nowrap",
              props.mode === "preview" ? "bg-surface-1 text-primary shadow-raised-100" : "text-tertiary hover:text-primary"
            )}
          >
            {t("modes.preview")}
          </button>
          {props.linkedPrinterId && (
            <Link
              to={`/w/${props.wsId}/printers/${props.linkedPrinterId}`}
              className="hidden sm:inline-flex items-center gap-1 h-7 px-2.5 text-12 font-medium text-tertiary hover:text-primary rounded-[5px] whitespace-nowrap"
            >
              <Printer className="h-3.5 w-3.5" />
              {t("modes.device")}
            </Link>
          )}
        </div>
      </div>

      {/* Row 1 Right (mobile) / Far Right (xl): Primary Slice + Send actions */}
      <div className="order-2 xl:order-3 flex items-center gap-1.5 shrink-0">
        {props.isSlicing ? (
          <Button size="sm" variant="danger" className="h-9 sm:h-8" onClick={props.onCancelSlice}>
            {t("toolbar.cancelSlice")}
          </Button>
        ) : (
          <Button
            size="sm"
            variant="secondary"
            className="h-9 sm:h-8 px-2.5 sm:px-3"
            disabled={!props.hasObjects}
            onClick={props.onSlice}
          >
            <Scissors className="h-3.5 w-3.5 shrink-0" />
            <span>{t("toolbar.slice")}</span>
          </Button>
        )}

        <Button
          size="sm"
          variant="primary"
          className="h-9 sm:h-8 px-2.5 sm:px-3"
          disabled={!props.hasSlice}
          aria-label={t("toolbar.send")}
          title={t("toolbar.send")}
          onClick={props.onSendToPrinter}
        >
          <Send className="h-3.5 w-3.5 shrink-0" />
          <span className="hidden sm:inline">{t("toolbar.send")}</span>
        </Button>
      </div>

      {/* Row 2 (mobile scrollable single line) / Center (xl): Tools + Engine + Export */}
      <div className="if-scroll-fade-x order-3 xl:order-2 flex items-center justify-between gap-2 overflow-x-auto scrollbar-none w-full xl:w-auto xl:flex-1 min-w-0 pt-1.5 xl:pt-0 border-t border-subtle/60 xl:border-t-0">
        {props.mode === "prepare" ? (
          <div className="flex items-center gap-1 shrink-0">
            <input
              ref={fileInputRef}
              type="file"
              multiple
              accept=".stl,.obj,.3mf,.step,.stp"
              className="hidden"
              onChange={(e) => {
                const files = Array.from(e.target.files ?? []);
                if (files.length > 0) props.onImportFiles(files);
                e.target.value = "";
              }}
            />
            <Button
              size="sm"
              variant="secondary"
              className="h-9 sm:h-8 shrink-0"
              disabled={props.isImporting}
              onClick={() => fileInputRef.current?.click()}
            >
              <Upload className="h-3.5 w-3.5 shrink-0" />
              {t("toolbar.import")}
            </Button>

            <div className="h-5 w-px bg-subtle mx-0.5 shrink-0" />

            {transformTools.map(({ id, icon: Icon, label, key }) => (
              <button
                key={id}
                type="button"
                title={`${label} (${key})`}
                onClick={() => props.onTransformModeChange(id)}
                className={cn(
                  "if-touch-target inline-flex h-9 w-9 sm:h-7 sm:w-7 shrink-0 items-center justify-center rounded-md border transition-colors",
                  props.transformMode === id
                    ? "border-accent-primary bg-accent-primary/15 text-accent-primary"
                    : "border-transparent text-secondary hover:bg-layer-transparent-hover hover:text-primary"
                )}
                aria-label={label}
              >
                <Icon className="h-4 w-4 sm:h-3.5 sm:w-3.5" />
              </button>
            ))}

            <button
              type="button"
              title={t("toolbar.mirrorX")}
              disabled={!props.hasSelection}
              onClick={props.onMirrorX}
              className="if-touch-target inline-flex h-9 w-9 sm:h-7 sm:w-7 shrink-0 items-center justify-center rounded-md text-secondary hover:bg-layer-transparent-hover hover:text-primary disabled:opacity-40"
              aria-label={t("toolbar.mirrorX")}
            >
              <FlipHorizontal2 className="h-4 w-4 sm:h-3.5 sm:w-3.5" />
            </button>
            <button
              type="button"
              title={t("toolbar.clone")}
              disabled={!props.hasSelection}
              onClick={props.onClone}
              className="if-touch-target inline-flex h-9 w-9 sm:h-7 sm:w-7 shrink-0 items-center justify-center rounded-md text-secondary hover:bg-layer-transparent-hover hover:text-primary disabled:opacity-40"
              aria-label={t("toolbar.clone")}
            >
              <Copy className="h-4 w-4 sm:h-3.5 sm:w-3.5" />
            </button>
            <button
              type="button"
              title={t("toolbar.delete")}
              disabled={!props.hasSelection}
              onClick={props.onDelete}
              className="if-touch-target inline-flex h-9 w-9 sm:h-7 sm:w-7 shrink-0 items-center justify-center rounded-md text-secondary hover:bg-danger-subtle/30 hover:text-danger-primary disabled:opacity-40"
              aria-label={t("toolbar.delete")}
            >
              <Trash2 className="h-4 w-4 sm:h-3.5 sm:w-3.5" />
            </button>

            <div className="h-5 w-px bg-subtle mx-0.5 shrink-0" />

            <button
              type="button"
              title={`${t("toolbar.arrange")} (A)`}
              disabled={!props.hasObjects}
              onClick={props.onArrange}
              className="if-touch-target inline-flex h-9 w-9 sm:h-7 sm:w-7 shrink-0 items-center justify-center rounded-md text-secondary hover:bg-layer-transparent-hover hover:text-primary disabled:opacity-40"
              aria-label={t("toolbar.arrange")}
            >
              <LayoutGrid className="h-4 w-4 sm:h-3.5 sm:w-3.5" />
            </button>
            <button
              type="button"
              title={t("toolbar.overhangs")}
              onClick={props.onToggleOverhangs}
              className={cn(
                "if-touch-target inline-flex h-9 w-9 sm:h-7 sm:w-7 shrink-0 items-center justify-center rounded-md border transition-colors",
                props.showOverhangs
                  ? "border-warning-primary bg-warning-subtle/30 text-warning-primary"
                  : "border-transparent text-secondary hover:bg-layer-transparent-hover hover:text-primary"
              )}
              aria-label={t("toolbar.overhangs")}
            >
              <Square className="h-4 w-4 sm:h-3.5 sm:w-3.5" />
            </button>
            <button
              type="button"
              title={t("toolbar.undo")}
              disabled={!props.canUndo}
              onClick={props.onUndo}
              className="if-touch-target inline-flex h-9 w-9 sm:h-7 sm:w-7 shrink-0 items-center justify-center rounded-md text-secondary hover:bg-layer-transparent-hover hover:text-primary disabled:opacity-40"
              aria-label={t("toolbar.undo")}
            >
              <Undo2 className="h-4 w-4 sm:h-3.5 sm:w-3.5" />
            </button>
            <button
              type="button"
              title={t("toolbar.redo")}
              disabled={!props.canRedo}
              onClick={props.onRedo}
              className="if-touch-target inline-flex h-9 w-9 sm:h-7 sm:w-7 shrink-0 items-center justify-center rounded-md text-secondary hover:bg-layer-transparent-hover hover:text-primary disabled:opacity-40"
              aria-label={t("toolbar.redo")}
            >
              <Redo2 className="h-4 w-4 sm:h-3.5 sm:w-3.5" />
            </button>
          </div>
        ) : (
          <div className="hidden xl:block" />
        )}

        <div className="flex items-center gap-1.5 shrink-0 pl-1 xl:pl-0">
          {props.linkedPrinterId && (
            <Link
              to={`/w/${props.wsId}/printers/${props.linkedPrinterId}`}
              className="sm:hidden inline-flex items-center gap-1 h-9 px-2.5 rounded-md border border-subtle bg-layer-1 text-12 font-medium text-secondary hover:text-primary whitespace-nowrap shrink-0"
            >
              <Printer className="h-3.5 w-3.5" />
              {t("modes.device")}
            </Link>
          )}
          <div className="flex items-center gap-1 shrink-0">
            <select
              aria-label={t("engine.label")}
              value={props.activeEngineId}
              onChange={(e) => {
                if (e.target.value === "__manage__") {
                  props.onManageWorkers();
                } else {
                  props.onEngineChange(e.target.value);
                }
              }}
              className="h-9 sm:h-7 max-w-[140px] sm:max-w-none rounded-md border border-subtle bg-layer-1 px-2 text-12 text-primary focus:outline-none focus:border-accent-primary"
            >
              <option value="browser">{t("engine.browser")}</option>
              {props.computeNodes.length > 0 && (
                <optgroup label={t("engine.computeNodes")}>
                  {props.computeNodes.map((n) => {
                    const statusLabel = !n.connected
                      ? t("engine.offlineShort")
                      : n.slicer_available && n.slicer_version
                        ? n.slicer_version
                        : t("engine.computeShort");
                    return (
                      <option key={n.id} value={`compute:${n.id}`}>
                        {n.display_name || n.name} ({statusLabel})
                      </option>
                    );
                  })}
                </optgroup>
              )}
              {externalWorkers.map((w) => (
                <option key={w.id} value={w.id}>
                  {w.name} ({w.mode === "browser_direct" ? t("engine.directShort") : t("engine.remoteShort")})
                </option>
              ))}
              <option value="__manage__">{t("engine.manage")}</option>
            </select>
            <button
              type="button"
              title={t("engine.manage")}
              onClick={props.onManageWorkers}
              className="if-touch-target inline-flex h-9 w-9 sm:h-7 sm:w-7 shrink-0 items-center justify-center rounded-md border border-subtle text-secondary hover:bg-layer-transparent-hover hover:text-primary"
              aria-label={t("engine.manage")}
            >
              <Settings2 className="h-4 w-4 sm:h-3.5 sm:w-3.5" />
            </button>
          </div>

          <Button
            size="sm"
            variant="ghost"
            className="h-9 sm:h-8 shrink-0"
            disabled={!props.hasSlice}
            onClick={props.onExport}
          >
            <Download className="h-3.5 w-3.5 shrink-0" />
            {t("toolbar.export")}
          </Button>
        </div>
      </div>
    </div>
  );
}
