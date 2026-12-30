export { WhiteboardsPage, type WhiteboardsPageProps } from "./WhiteboardsPage";
export { WhiteboardCanvas, type WhiteboardCanvasProps } from "./WhiteboardCanvas";
export {
  fetchWhiteboards,
  fetchWhiteboard,
  createWhiteboard,
  updateWhiteboard,
  deleteWhiteboard,
  whiteboardKeys,
} from "./api";
export type {
  Whiteboard,
  WhiteboardSummary,
  WhiteboardScene,
  WhiteboardElement,
  WhiteboardElementType,
  WhiteboardTool,
  CreateWhiteboardPayload,
  UpdateWhiteboardPayload,
} from "./types";
