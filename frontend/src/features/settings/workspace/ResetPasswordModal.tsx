import { useEffect, useState, type FormEvent } from "react";
import { useMutation } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Check, Copy, Eye, EyeOff, KeyRound, RefreshCw, X } from "lucide-react";
import { api, ApiError } from "../../../api/client";
import { Button, Input, Modal } from "../../../components/ui";
import { SettingsNotice } from "../SettingsComponents";
import { copyToClipboard } from "../constants";

interface PasswordRuleCheck {
  id: "length" | "upper" | "lower" | "digit" | "special";
  passed: boolean;
}

export function evaluateStrongPassword(password: string): {
  rules: PasswordRuleCheck[];
  valid: boolean;
} {
  const length = Array.from(password).length >= 12 && new TextEncoder().encode(password).length <= 128;
  const upper = /[A-Z]/.test(password);
  const lower = /[a-z]/.test(password);
  const digit = /[0-9]/.test(password);
  const special = /[^A-Za-z0-9\s]/.test(password) && !password.includes("\0");
  const rules: PasswordRuleCheck[] = [
    { id: "length", passed: length },
    { id: "upper", passed: upper },
    { id: "lower", passed: lower },
    { id: "digit", passed: digit },
    { id: "special", passed: special },
  ];
  return { rules, valid: rules.every((r) => r.passed) };
}

export function generateStrongPassword(length = 16): string {
  const upper = "ABCDEFGHJKLMNPQRSTUVWXYZ";
  const lower = "abcdefghijkmnopqrstuvwxyz";
  const digits = "23456789";
  const special = "!@#$%^&*()-_=+[]?";
  const all = upper + lower + digits + special;

  const pick = (pool: string): string => {
    const arr = new Uint32Array(1);
    crypto.getRandomValues(arr);
    return pool[arr[0] % pool.length];
  };

  const chars = [pick(upper), pick(lower), pick(digits), pick(special)];
  while (chars.length < Math.max(12, length)) {
    chars.push(pick(all));
  }
  for (let i = chars.length - 1; i > 0; i--) {
    const arr = new Uint32Array(1);
    crypto.getRandomValues(arr);
    const j = arr[0] % (i + 1);
    const tmp = chars[i];
    chars[i] = chars[j];
    chars[j] = tmp;
  }
  return chars.join("");
}

export function StrongPasswordChecklist({ password }: { password: string }) {
  const { t } = useTranslation("settings");
  const { rules } = evaluateStrongPassword(password);
  return (
    <ul className="grid grid-cols-1 sm:grid-cols-2 gap-1 text-11" aria-live="polite">
      {rules.map((r) => (
        <li
          key={r.id}
          className={`flex items-center gap-1.5 ${
            r.passed ? "text-success-primary" : "text-tertiary"
          }`}
        >
          {r.passed ? (
            <Check className="h-3 w-3 shrink-0" aria-hidden="true" />
          ) : (
            <X className="h-3 w-3 shrink-0 opacity-60" aria-hidden="true" />
          )}
          <span>{t(`adminUsers.passwordRules.${r.id}`)}</span>
        </li>
      ))}
    </ul>
  );
}

export function ResetPasswordModal({
  open,
  target,
  onClose,
  onSuccess,
}: {
  open: boolean;
  target: { userId: string; name: string; email: string } | null;
  onClose: () => void;
  onSuccess?: (message: string) => void;
}) {
  const { t } = useTranslation("settings");
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [show, setShow] = useState(false);
  const [copied, setCopied] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (open) {
      setPassword("");
      setConfirm("");
      setShow(false);
      setCopied(false);
      setError("");
    }
  }, [open, target?.userId]);

  const mutation = useMutation({
    mutationFn: (payload: { userId: string; new_password: string }) =>
      api.postData<{ message: string; sessions_revoked: boolean }>(
        `/api/v1/admin/users/${encodeURIComponent(payload.userId)}/password`,
        { new_password: payload.new_password }
      ),
    onSuccess: () => {
      const name = target?.name ?? "";
      setPassword("");
      setConfirm("");
      setError("");
      onClose();
      onSuccess?.(t("adminUsers.resetSuccess", { name }));
    },
    onError: (err) => {
      setError(err instanceof ApiError ? err.message : t("adminUsers.resetFailed"));
    },
  });

  const strength = evaluateStrongPassword(password);
  const matches = confirm.length > 0 && password === confirm;
  const canSubmit = Boolean(target) && strength.valid && matches && !mutation.isPending;

  const handleGenerate = () => {
    const next = generateStrongPassword(16);
    setPassword(next);
    setConfirm(next);
    setShow(true);
    setCopied(false);
    setError("");
  };

  const handleCopy = async () => {
    if (!password) return;
    try {
      await copyToClipboard(password);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1800);
    } catch {
      setCopied(false);
    }
  };

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!target || !strength.valid) {
      setError(t("adminUsers.passwordWeakError"));
      return;
    }
    if (password !== confirm) {
      setError(t("adminUsers.passwordMismatch"));
      return;
    }
    setError("");
    mutation.mutate({ userId: target.userId, new_password: password });
  };

  return (
    <Modal
      open={open}
      onClose={() => {
        if (!mutation.isPending) {
          setPassword("");
          setConfirm("");
          onClose();
        }
      }}
      title={t("adminUsers.resetModalTitle")}
      size="sm"
      footer={
        <>
          <Button variant="ghost" disabled={mutation.isPending} onClick={onClose}>
            {t("common.cancel")}
          </Button>
          <Button
            type="submit"
            form="admin-reset-password-form"
            variant="primary"
            disabled={!canSubmit}
            loading={mutation.isPending}
          >
            <KeyRound className="h-3.5 w-3.5" aria-hidden="true" />
            <span>{t("adminUsers.resetSubmit")}</span>
          </Button>
        </>
      }
    >
      <form id="admin-reset-password-form" onSubmit={handleSubmit} className="space-y-4">
        {target && (
          <p className="text-12 text-secondary">
            {t("adminUsers.resetTarget", { name: target.name, email: target.email })}
          </p>
        )}

        <div className="space-y-2">
          <div className="flex items-center justify-between gap-2">
            <label htmlFor="admin-new-password" className="text-12 font-medium text-secondary">
              {t("adminUsers.newPasswordLabel")}
            </label>
            <div className="flex items-center gap-1">
              <Button type="button" variant="ghost" size="xs" onClick={handleGenerate}>
                <RefreshCw className="h-3 w-3" aria-hidden="true" />
                <span>{t("adminUsers.generatePassword")}</span>
              </Button>
              {password && (
                <Button type="button" variant="ghost" size="xs" onClick={() => void handleCopy()}>
                  {copied ? (
                    <Check className="h-3 w-3 text-success-primary" aria-hidden="true" />
                  ) : (
                    <Copy className="h-3 w-3" aria-hidden="true" />
                  )}
                  <span>{copied ? t("common.copied") : t("common.copy")}</span>
                </Button>
              )}
            </div>
          </div>
          <div className="relative">
            <Input
              id="admin-new-password"
              type={show ? "text" : "password"}
              value={password}
              autoComplete="new-password"
              autoFocus
              onChange={(e) => setPassword(e.target.value)}
              className="pr-9 font-code"
              required
            />
            <button
              type="button"
              onClick={() => setShow((v) => !v)}
              aria-label={show ? t("adminUsers.hidePassword") : t("adminUsers.showPassword")}
              className="absolute right-2 top-1/2 -translate-y-1/2 p-1 text-tertiary hover:text-primary"
            >
              {show ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
            </button>
          </div>
          <StrongPasswordChecklist password={password} />
        </div>

        <Input
          id="admin-confirm-password"
          type={show ? "text" : "password"}
          label={t("adminUsers.confirmPasswordLabel")}
          value={confirm}
          autoComplete="new-password"
          onChange={(e) => setConfirm(e.target.value)}
          className="font-code"
          required
        />
        {confirm.length > 0 && !matches && (
          <p className="text-11 text-danger-primary">{t("adminUsers.passwordMismatch")}</p>
        )}

        {error && <SettingsNotice variant="danger">{error}</SettingsNotice>}
      </form>
    </Modal>
  );
}
