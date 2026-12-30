export type WhiteboardTool = "select" | "pan" | "sticky" | "rect" | "ellipse" | "text" | "arrow";

export type WhiteboardElementType = "sticky" | "rect" | "ellipse" | "text" | "arrow";

export interface WhiteboardElement {
  id: string;
  type: WhiteboardElementType;
  x: number;
  y: number;
  width: number;
  height: number;
  x2?: number;
  y2?: number;
  text?: string;
  color: string;
}

export interface WhiteboardScene {
  version?: number;
  elements: WhiteboardElement[];
  viewBox?: { x: number; y: number; zoom: number };
}

export interface WhiteboardSummary {
  id: string;
  workspace_id: string;
  project_id: string | null;
  page_id: string | null;
  title: string;
  thumbnail_url: string;
  created_by: string | null;
  updated_by: string | null;
  created_at: string;
  updated_at: string;
}

export interface Whiteboard extends WhiteboardSummary {
  scene: WhiteboardScene;
}

export interface CreateWhiteboardPayload {
  title: string;
  project_id?: string | null;
  page_id?: string | null;
  scene?: WhiteboardScene;
}

export interface UpdateWhiteboardPayload {
  title?: string;
  scene?: WhiteboardScene;
  thumbnail_url?: string;
}

export type WhiteboardTFn = (key: string, opts?: Record<string, unknown>) => string;
