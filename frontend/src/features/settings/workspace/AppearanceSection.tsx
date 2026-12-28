import { Check, Monitor, Moon, Sun } from "lucide-react";
import { useTheme, type ThemePreference } from "../../../hooks/useTheme";
import { cn } from "../../../components/ui";
import { SettingsCard } from "../SettingsComponents";

const THEME_OPTIONS: {
  id: ThemePreference;
  label: string;
  description: string;
  icon: typeof Sun;
}[] = [
  {
    id: "light",
    label: "浅色模式",
    description: "明亮清爽的界面，适合白天或高亮度环境。",
    icon: Sun,
  },
  {
    id: "dark",
    label: "深色模式",
    description: "柔和护眼的深色界面，适合暗光环境长时间使用。",
    icon: Moon,
  },
  {
    id: "system",
    label: "跟随系统",
    description: "自动根据操作系统的外观设置切换浅色或深色。",
    icon: Monitor,
  },
];

function ThemePreview({ mode }: { mode: ThemePreference }) {
  if (mode === "light") {
    return (
      <div className="flex h-24 overflow-hidden rounded-lg border border-black/10 bg-[#f6f7f9] p-2 gap-1.5">
        <div className="w-10 rounded bg-white border border-black/5 p-1 space-y-1">
          <div className="h-2 w-full rounded-sm bg-[#3f76ff]/25" />
          <div className="h-1.5 w-3/4 rounded-sm bg-black/10" />
          <div className="h-1.5 w-4/5 rounded-sm bg-black/10" />
        </div>
        <div className="flex-1 rounded bg-white border border-black/5 p-1.5 space-y-1.5">
          <div className="h-2 w-1/2 rounded-sm bg-black/15" />
          <div className="h-1.5 w-4/5 rounded-sm bg-black/10" />
          <div className="mt-2 grid grid-cols-2 gap-1">
            <div className="h-7 rounded bg-[#f3f4f6] border border-black/5" />
            <div className="h-7 rounded bg-[#f3f4f6] border border-black/5" />
          </div>
        </div>
      </div>
    );
  }

  if (mode === "dark") {
    return (
      <div className="flex h-24 overflow-hidden rounded-lg border border-white/10 bg-[#141517] p-2 gap-1.5">
        <div className="w-10 rounded bg-[#1d1f23] border border-white/5 p-1 space-y-1">
          <div className="h-2 w-full rounded-sm bg-[#3f76ff]/40" />
          <div className="h-1.5 w-3/4 rounded-sm bg-white/15" />
          <div className="h-1.5 w-4/5 rounded-sm bg-white/10" />
        </div>
        <div className="flex-1 rounded bg-[#1d1f23] border border-white/5 p-1.5 space-y-1.5">
          <div className="h-2 w-1/2 rounded-sm bg-white/25" />
          <div className="h-1.5 w-4/5 rounded-sm bg-white/10" />
          <div className="mt-2 grid grid-cols-2 gap-1">
            <div className="h-7 rounded bg-[#26292e] border border-white/5" />
            <div className="h-7 rounded bg-[#26292e] border border-white/5" />
          </div>
        </div>
      </div>
    );
  }

  return (
    <div className="flex h-24 overflow-hidden rounded-lg border border-subtle">
      <div className="flex flex-1 flex-col bg-[#f6f7f9] p-2 gap-1.5 border-r border-subtle">
        <div className="h-2 w-10 rounded-sm bg-[#3f76ff]/30" />
        <div className="flex-1 rounded bg-white border border-black/5 p-1 space-y-1">
          <div className="h-1.5 w-3/4 rounded-sm bg-black/15" />
          <div className="h-1.5 w-1/2 rounded-sm bg-black/10" />
        </div>
      </div>
      <div className="flex flex-1 flex-col bg-[#141517] p-2 gap-1.5">
        <div className="h-2 w-10 rounded-sm bg-[#3f76ff]/45" />
        <div className="flex-1 rounded bg-[#1d1f23] border border-white/5 p-1 space-y-1">
          <div className="h-1.5 w-3/4 rounded-sm bg-white/25" />
          <div className="h-1.5 w-1/2 rounded-sm bg-white/15" />
        </div>
      </div>
    </div>
  );
}

export function AppearanceSection() {
  const { theme, resolvedTheme, systemTheme, setTheme } = useTheme();

  return (
    <div className="space-y-6">
      <SettingsCard
        title="界面主题"
        description="选择你偏好的 InfoFlow 显示主题。设置会保存在当前浏览器中并即时生效。"
        footer={
          <span className="text-12 text-tertiary">
            当前实际应用：
            <strong className="ml-1 font-medium text-primary">
              {resolvedTheme === "dark" ? "深色模式" : "浅色模式"}
            </strong>
            {theme === "system" && (
              <span className="ml-1">
                （系统检测为{systemTheme === "dark" ? "深色" : "浅色"}）
              </span>
            )}
          </span>
        }
      >
        <div
          className="grid grid-cols-1 gap-4 sm:grid-cols-3"
          role="radiogroup"
          aria-label="选择界面主题"
        >
          {THEME_OPTIONS.map((option) => {
            const selected = theme === option.id;
            const Icon = option.icon;
            return (
              <button
                key={option.id}
                type="button"
                role="radio"
                aria-checked={selected}
                onClick={() => setTheme(option.id)}
                className={cn(
                  "group relative flex flex-col rounded-xl border p-3 text-left transition-all",
                  "focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-strong",
                  selected
                    ? "border-accent-strong bg-accent-subtle/40 shadow-raised-100"
                    : "border-subtle bg-surface-1 hover:border-strong hover:bg-layer-1/50"
                )}
              >
                <ThemePreview mode={option.id} />

                <div className="mt-3 flex items-center justify-between gap-2">
                  <div className="flex items-center gap-1.5">
                    <Icon
                      className={cn(
                        "h-4 w-4 shrink-0",
                        selected ? "text-accent-primary" : "text-icon-tertiary"
                      )}
                    />
                    <span className="text-13 font-semibold text-primary">{option.label}</span>
                  </div>
                  <span
                    className={cn(
                      "flex h-4 w-4 items-center justify-center rounded-full border transition-colors",
                      selected
                        ? "border-transparent bg-accent-primary text-white"
                        : "border-strong bg-surface-1"
                    )}
                  >
                    {selected && <Check className="h-2.5 w-2.5" />}
                  </span>
                </div>

                <p className="mt-1.5 text-12 text-secondary leading-relaxed">
                  {option.description}
                </p>
              </button>
            );
          })}
        </div>
      </SettingsCard>
    </div>
  );
}
