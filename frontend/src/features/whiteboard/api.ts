import { useTranslation } from "react-i18next";
import { api } from "../../api/client";
import type {
  CreateWhiteboardPayload,
  UpdateWhiteboardPayload,
  Whiteboard,
  WhiteboardScene,
  WhiteboardSummary,
  WhiteboardTFn,
} from "./types";

const base = (wsId: string) => `/api/v1/workspaces/${wsId}/whiteboards`;

export const whiteboardKeys = {
  all: (wsId: string) => ["whiteboards", wsId] as const,
  list: (wsId: string, projectId?: string, pageId?: string) =>
    ["whiteboards", wsId, "list", projectId ?? "", pageId ?? ""] as const,
  detail: (wsId: string, boardId: string) => ["whiteboards", wsId, "detail", boardId] as const,
};

export async function fetchWhiteboards(
  wsId: string,
  opts: { project_id?: string; page_id?: string } = {}
): Promise<WhiteboardSummary[]> {
  const res = await api.get<{ data?: WhiteboardSummary[] }>(base(wsId), {
    project_id: opts.project_id,
    page_id: opts.page_id,
  });
  return Array.isArray(res?.data) ? res.data : [];
}

export async function fetchWhiteboard(wsId: string, boardId: string): Promise<Whiteboard> {
  const raw = await api.getData<Whiteboard>(`${base(wsId)}/${boardId}`);
  const scene: WhiteboardScene =
    raw.scene && Array.isArray(raw.scene.elements) ? raw.scene : { version: 1, elements: [] };
  return { ...raw, scene };
}

export function createWhiteboard(wsId: string, payload: CreateWhiteboardPayload) {
  return api.postData<Whiteboard>(base(wsId), {
    ...payload,
    scene: payload.scene ?? { version: 1, elements: [] },
  });
}

export function updateWhiteboard(wsId: string, boardId: string, payload: UpdateWhiteboardPayload) {
  return api.patchData<Whiteboard>(`${base(wsId)}/${boardId}`, payload);
}

export function deleteWhiteboard(wsId: string, boardId: string) {
  return api.delete<void>(`${base(wsId)}/${boardId}`);
}

export function useWhiteboardT(): WhiteboardTFn {
  const { t } = useTranslation("whiteboard" as never);
  return t as unknown as WhiteboardTFn;
}
