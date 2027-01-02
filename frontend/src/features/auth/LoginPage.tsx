import { useRef, useState, type FormEvent } from "react";
import { Link, Navigate, useLocation, useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { ApiError } from "../../api/client";
import { useAuth } from "../../hooks/useAuth";
import { Button, Input } from "../../components/ui";
import { AuthLayout } from "./AuthLayout";

const AUTH_ONLY_PREFIXES = ["/setup", "/login", "/register"] as const;

function getSafeRedirectPath(raw: unknown): string {
  if (typeof raw !== "string") return "/";
  if (!raw.startsWith("/") || raw.startsWith("//") || raw.startsWith("/\\")) {
    return "/";
  }
  if (/[\u0000-\u001f\u007f]/.test(raw)) {
    return "/";
  }
  const pathname = raw.split(/[?#]/, 1)[0];
  if (AUTH_ONLY_PREFIXES.some((prefix) => pathname === prefix || pathname.startsWith(`${prefix}/`))) {
    return "/";
  }
  return raw;
}

export function LoginPage() {
  const { t } = useTranslation("auth");
  const navigate = useNavigate();
  const location = useLocation();
  const { login, status, isAuthenticated } = useAuth();
  const completedRef = useRef(false);

  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [submitting, setSubmitting] = useState(false);

  const searchParams = new URLSearchParams(location.search);
  const rawFrom =
    (location.state as { from?: unknown } | null)?.from ?? searchParams.get("redirect");
  const from = getSafeRedirectPath(rawFrom);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setError("");
    setSubmitting(true);
    try {
      await login({ email: email.trim(), password });
      completedRef.current = true;
      navigate(from, { replace: true });
    } catch (err) {
      if (err instanceof ApiError && (err.status === 429 || err.code === "RATE_LIMITED")) {
        setError(t("login.rateLimited"));
      } else {
        setError(err instanceof ApiError ? err.message : t("login.invalidCredentials"));
      }
    } finally {
      setSubmitting(false);
    }
  };

  if (!submitting && !completedRef.current && status && !status.initialized) {
    return <Navigate to="/setup" replace />;
  }

  if (!submitting && !completedRef.current && isAuthenticated) {
    return <Navigate to={from} replace />;
  }

  return (
    <AuthLayout
      title={t("login.title")}
      footer={
        status?.registration_open ? (
          <span>
            {t("login.newTo")}{" "}
            <Link to="/register" className="text-link-primary font-medium hover:underline">
              {t("login.createAccountLink")}
            </Link>
          </span>
        ) : (
          <span>{t("login.needAccess")}</span>
        )
      }
    >
      <form onSubmit={handleSubmit} className="space-y-4">
        <Input
          id="login-email"
          type="email"
          label={t("login.emailLabel")}
          placeholder={t("login.emailPlaceholder")}
          autoComplete="email"
          value={email}
          onChange={(e) => setEmail(e.target.value)}
          required
          autoFocus
        />
        <Input
          id="login-password"
          type="password"
          label={t("login.passwordLabel")}
          placeholder={t("login.passwordPlaceholder")}
          autoComplete="current-password"
          value={password}
          onChange={(e) => setPassword(e.target.value)}
          required
        />

        {error && (
          <div className="rounded-md bg-danger-subtle border border-danger-subtle px-3 py-2 text-12 text-danger-primary">
            {error}
          </div>
        )}

        <Button type="submit" variant="primary" size="lg" loading={submitting} className="w-full">
          {t("login.submit")}
        </Button>
      </form>
    </AuthLayout>
  );
}
