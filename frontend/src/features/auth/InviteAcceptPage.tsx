import { useState, type FormEvent } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, ApiError } from "../../api/client";
import { authQueryKeys, useAuth } from "../../hooks/useAuth";
import type { AcceptInviteResponse, InvitePreview } from "../../types/api";
import { Badge, Button, Input, Spinner } from "../../components/ui";
import { AuthLayout } from "./AuthLayout";

export function InviteAcceptPage() {
  const { token } = useParams<{ token: string }>();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { user, isAuthenticated, setSessionUser } = useAuth();

  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [submitting, setSubmitting] = useState(false);

  const previewQuery = useQuery({
    queryKey: ["invite-preview", token],
    queryFn: () => api.getData<InvitePreview>(`/api/v1/invites/${encodeURIComponent(token || "")}`),
    enabled: Boolean(token),
    retry: false,
  });

  const invite = previewQuery.data;

  const handleAcceptAuthenticated = async () => {
    if (!token) return;
    setError("");
    setSubmitting(true);
    try {
      const res = await api.postData<AcceptInviteResponse>(
        `/api/v1/invites/${encodeURIComponent(token)}/accept`,
        {}
      );
      await queryClient.invalidateQueries({ queryKey: ["workspaces"] });
      navigate(res?.workspace_id ? `/w/${res.workspace_id}` : "/", { replace: true });
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Failed to accept invite.");
    } finally {
      setSubmitting(false);
    }
  };

  const handleSignupAndAccept = async (e: FormEvent) => {
    e.preventDefault();
    if (!token) return;
    setError("");
    if (password.length < 8) {
      setError("Password must be at least 8 characters.");
      return;
    }
    setSubmitting(true);
    try {
      const res = await api.postData<AcceptInviteResponse>(
        `/api/v1/invites/${encodeURIComponent(token)}/accept`,
        {
          name: name.trim(),
          email: email.trim(),
          password,
        }
      );
      if (res?.user) {
        setSessionUser({
          user: {
            ...res.user,
            is_active: true,
            created_at: "",
            updated_at: "",
          },
          token: res.token,
        });
        await queryClient.invalidateQueries({ queryKey: authQueryKeys.me });
      }
      await queryClient.invalidateQueries({ queryKey: ["workspaces"] });
      navigate(res?.workspace_id ? `/w/${res.workspace_id}` : "/", { replace: true });
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Could not accept invite.");
    } finally {
      setSubmitting(false);
    }
  };

  if (previewQuery.isLoading) {
    return (
      <AuthLayout title="Loading invitation...">
        <div className="flex justify-center py-8">
          <Spinner size="lg" />
        </div>
      </AuthLayout>
    );
  }

  if (previewQuery.isError || !invite) {
    return (
      <AuthLayout
        title="Invitation unavailable"
        subtitle="This invite link may have expired, reached its usage limit, or been revoked."
        footer={
          <Link to="/login" className="text-link-primary font-medium hover:underline">
            Go to sign in
          </Link>
        }
      >
        <p className="text-13 text-secondary">
          Ask your workspace administrator to generate a new invite link.
        </p>
      </AuthLayout>
    );
  }

  return (
    <AuthLayout
      title={`Join ${invite.workspace_name}`}
      subtitle="You've been invited to collaborate on InfoFlow."
      footer={
        !isAuthenticated ? (
          <span>
            Already have an account?{" "}
            <Link
              to="/login"
              state={{ from: `/invite/${token}` }}
              className="text-link-primary font-medium hover:underline"
            >
              Sign in first
            </Link>
          </span>
        ) : undefined
      }
    >
      <div className="mb-5 flex items-center justify-between rounded-lg bg-layer-1 border border-subtle px-3.5 py-2.5">
        <div>
          <p className="text-13 font-medium text-primary">{invite.workspace_name}</p>
          <p className="text-11 text-tertiary font-code">/{invite.workspace_slug}</p>
        </div>
        <Badge variant="accent" size="md">
          {invite.role}
        </Badge>
      </div>

      {invite.email_required && (
        <div className="mb-4 rounded-md bg-layer-1 border border-subtle px-3 py-2 text-12 text-secondary">
          This invitation is restricted to{" "}
          <span className="font-medium font-code text-primary">
            {invite.email_hint || "a specific email address"}
          </span>
          .
        </div>
      )}

      {isAuthenticated ? (
        <div className="space-y-4">
          <p className="text-13 text-secondary">
            Signed in as <span className="font-medium text-primary">{user?.email}</span>.
          </p>
          {error && (
            <div className="rounded-md bg-danger-subtle px-3 py-2 text-12 text-danger-primary">
              {error}
            </div>
          )}
          <Button
            variant="primary"
            size="lg"
            loading={submitting}
            onClick={() => void handleAcceptAuthenticated()}
            className="w-full"
          >
            Accept invitation
          </Button>
        </div>
      ) : (
        <form onSubmit={handleSignupAndAccept} className="space-y-4">
          <Input
            id="invite-name"
            label="Full name"
            placeholder="Your name"
            value={name}
            onChange={(e) => setName(e.target.value)}
            required
            autoFocus
          />
          <Input
            id="invite-email"
            type="email"
            label="Email"
            placeholder={invite.email_hint || "you@company.com"}
            hint={
              invite.email_required && invite.email_hint
                ? `Use the invited email (${invite.email_hint})`
                : undefined
            }
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            required
          />
          <Input
            id="invite-password"
            type="password"
            label="Password"
            placeholder="At least 8 characters"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            required
            minLength={8}
          />
          {error && (
            <div className="rounded-md bg-danger-subtle px-3 py-2 text-12 text-danger-primary">
              {error}
            </div>
          )}
          <Button type="submit" variant="primary" size="lg" loading={submitting} className="w-full">
            Create account &amp; join
          </Button>
        </form>
      )}
    </AuthLayout>
  );
}
