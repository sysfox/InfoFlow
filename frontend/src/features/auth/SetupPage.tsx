import { useState, type FormEvent } from "react";
import { useNavigate } from "react-router-dom";
import { ApiError } from "../../api/client";
import { useAuth } from "../../hooks/useAuth";
import { Button, Input } from "../../components/ui";
import { AuthLayout } from "./AuthLayout";

export function SetupPage() {
  const navigate = useNavigate();
  const { setup } = useAuth();

  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [workspaceName, setWorkspaceName] = useState("My Workspace");
  const [workspaceSlug, setWorkspaceSlug] = useState("my-workspace");
  const [error, setError] = useState("");
  const [submitting, setSubmitting] = useState(false);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setError("");
    if (password.length < 8) {
      setError("Password must be at least 8 characters.");
      return;
    }
    setSubmitting(true);
    try {
      const auth = await setup({
        name: name.trim(),
        email: email.trim(),
        password,
        workspace_name: workspaceName.trim() || undefined,
        workspace_slug: workspaceSlug.trim() || undefined,
      });
      if (auth.workspace?.id) {
        navigate(`/w/${auth.workspace.id}`, { replace: true });
      } else {
        navigate("/", { replace: true });
      }
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Setup failed. Please check the server logs.");
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <AuthLayout
      title="Welcome to InfoFlow"
      subtitle="Create the initial owner account and workspace to get started."
    >
      <form onSubmit={handleSubmit} className="space-y-4">
        <Input
          id="setup-name"
          label="Full name"
          placeholder="Alex Rivera"
          value={name}
          onChange={(e) => setName(e.target.value)}
          required
          autoFocus
        />
        <Input
          id="setup-email"
          type="email"
          label="Work email"
          placeholder="alex@company.com"
          autoComplete="email"
          value={email}
          onChange={(e) => setEmail(e.target.value)}
          required
        />
        <Input
          id="setup-password"
          type="password"
          label="Password"
          placeholder="At least 8 characters"
          autoComplete="new-password"
          value={password}
          onChange={(e) => setPassword(e.target.value)}
          required
          minLength={8}
        />
        <div className="pt-2 border-t border-subtle space-y-3">
          <Input
            id="setup-ws-name"
            label="Initial workspace"
            placeholder="My Workspace"
            value={workspaceName}
            onChange={(e) => {
              const val = e.target.value;
              setWorkspaceName(val);
              setWorkspaceSlug(
                val
                  .toLowerCase()
                  .replace(/[^a-z0-9]+/g, "-")
                  .replace(/^-+|-+$/g, "")
                  .slice(0, 40)
              );
            }}
          />
          <Input
            id="setup-ws-slug"
            label="Workspace slug"
            placeholder="my-workspace"
            value={workspaceSlug}
            onChange={(e) =>
              setWorkspaceSlug(
                e.target.value.toLowerCase().replace(/[^a-z0-9-]/g, "")
              )
            }
          />
        </div>

        {error && (
          <div className="rounded-md bg-danger-subtle border border-danger-subtle px-3 py-2 text-12 text-danger-primary">
            {error}
          </div>
        )}

        <Button type="submit" variant="primary" size="lg" loading={submitting} className="w-full">
          Initialize InfoFlow
        </Button>
      </form>
    </AuthLayout>
  );
}
