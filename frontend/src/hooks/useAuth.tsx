import { createContext, useCallback, useContext, useMemo, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, ApiError, setBearerToken } from "../api/client";
import type { AuthResponse, SystemStatus, User } from "../types/api";

export interface LoginPayload {
  email: string;
  password: string;
}

export interface RegisterPayload {
  name: string;
  email: string;
  password: string;
}

export interface SetupPayload {
  name: string;
  email: string;
  password: string;
  workspace_name?: string;
  workspace_slug?: string;
}

interface AuthContextValue {
  status: SystemStatus | null;
  statusLoading: boolean;
  statusError: boolean;
  user: User | null;
  userLoading: boolean;
  userError: boolean;
  isLoading: boolean;
  isAuthenticated: boolean;
  refetchAuth: () => Promise<void>;
  login: (payload: LoginPayload) => Promise<AuthResponse>;
  register: (payload: RegisterPayload) => Promise<AuthResponse>;
  setup: (payload: SetupPayload) => Promise<AuthResponse>;
  logout: () => Promise<void>;
  setSessionUser: (auth: AuthResponse) => void;
}

const AuthContext = createContext<AuthContextValue | null>(null);

const AUTH_RETRY_BASE_MS = import.meta.env.MODE === "test" ? 10 : 1000;

function isRetryableAuthError(err: unknown): boolean {
  if (err instanceof ApiError && err.status >= 400 && err.status < 500) {
    return false;
  }
  return true;
}

function authRetryDelay(attempt: number): number {
  return Math.min(AUTH_RETRY_BASE_MS * 2 ** attempt, AUTH_RETRY_BASE_MS * 4);
}

export const authQueryKeys = {
  status: ["system", "status"] as const,
  me: ["auth", "me"] as const,
};

const isUserScopedQuery = (query: { queryKey: readonly unknown[] }) =>
  query.queryKey[0] !== "system" && query.queryKey[0] !== "auth";

export function AuthProvider({ children }: { children: ReactNode }) {
  const queryClient = useQueryClient();

  const statusQuery = useQuery({
    queryKey: authQueryKeys.status,
    queryFn: () => api.getData<SystemStatus>("/api/v1/system/status"),
    staleTime: 30_000,
    retry: (failureCount, err) => isRetryableAuthError(err) && failureCount < 3,
    retryDelay: authRetryDelay,
  });

  const meQuery = useQuery({
    queryKey: authQueryKeys.me,
    queryFn: async () => {
      try {
        return await api.getData<User>("/api/v1/auth/me");
      } catch (err) {
        if (err instanceof ApiError && err.status === 401) {
          setBearerToken(null);
          await queryClient.cancelQueries({ predicate: isUserScopedQuery });
          queryClient.removeQueries({ predicate: isUserScopedQuery });
          return null;
        }
        throw err;
      }
    },
    staleTime: 60_000,
    retry: (failureCount, err) => isRetryableAuthError(err) && failureCount < 4,
    retryDelay: authRetryDelay,
  });

  const setSessionUser = useCallback(
    (auth: AuthResponse) => {
      setBearerToken(auth.token ?? null);
      void queryClient.cancelQueries({ predicate: isUserScopedQuery });
      queryClient.removeQueries({ predicate: isUserScopedQuery });
      queryClient.setQueryData(authQueryKeys.me, auth.user);
      void queryClient.invalidateQueries({ queryKey: ["workspaces"] });
    },
    [queryClient]
  );

  const login = useCallback(
    async (payload: LoginPayload) => {
      const auth = await api.postData<AuthResponse>("/api/v1/auth/login", payload);
      await queryClient.cancelQueries({ predicate: isUserScopedQuery });
      setSessionUser(auth);
      return auth;
    },
    [queryClient, setSessionUser]
  );

  const register = useCallback(
    async (payload: RegisterPayload) => {
      const auth = await api.postData<AuthResponse>("/api/v1/auth/register", payload);
      await queryClient.cancelQueries({ predicate: isUserScopedQuery });
      setSessionUser(auth);
      return auth;
    },
    [queryClient, setSessionUser]
  );

  const setup = useCallback(
    async (payload: SetupPayload) => {
      const auth = await api.postData<AuthResponse>("/api/v1/auth/setup", payload);
      setBearerToken(auth.token ?? null);
      await queryClient.cancelQueries({ predicate: isUserScopedQuery });
      queryClient.removeQueries({ predicate: isUserScopedQuery });
      queryClient.setQueryData(authQueryKeys.me, auth.user);
      queryClient.setQueryData<SystemStatus>(authQueryKeys.status, (prev) =>
        prev
          ? { ...prev, initialized: true }
          : { name: "InfoFlow", initialized: true, registration_open: false, ui_embedded: false }
      );
      await queryClient.invalidateQueries({ queryKey: authQueryKeys.status });
      await queryClient.invalidateQueries({ queryKey: ["workspaces"] });
      return auth;
    },
    [queryClient]
  );

  const logout = useCallback(async () => {
    try {
      await api.post("/api/v1/auth/logout");
    } catch {
      // always clear local session state
    }
    setBearerToken(null);
    await queryClient.cancelQueries({
      predicate: (query) => query.queryKey[0] !== "system",
    });
    queryClient.removeQueries({ predicate: isUserScopedQuery });
    queryClient.setQueryData(authQueryKeys.me, null);
  }, [queryClient]);

  const refetchAuth = useCallback(async () => {
    await Promise.all([statusQuery.refetch(), meQuery.refetch()]);
  }, [statusQuery, meQuery]);

  const value = useMemo<AuthContextValue>(
    () => ({
      status: statusQuery.data ?? null,
      statusLoading: statusQuery.isLoading,
      statusError: statusQuery.isError,
      user: meQuery.data ?? null,
      userLoading: meQuery.isLoading,
      userError: meQuery.isError,
      isLoading: statusQuery.isLoading || meQuery.isLoading,
      isAuthenticated: Boolean(meQuery.data),
      refetchAuth,
      login,
      register,
      setup,
      logout,
      setSessionUser,
    }),
    [statusQuery.data, statusQuery.isLoading, statusQuery.isError, meQuery.data, meQuery.isLoading, meQuery.isError, refetchAuth, login, register, setup, logout, setSessionUser]
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): AuthContextValue {
  const ctx = useContext(AuthContext);
  if (!ctx) {
    throw new Error("useAuth must be used inside <AuthProvider>");
  }
  return ctx;
}
