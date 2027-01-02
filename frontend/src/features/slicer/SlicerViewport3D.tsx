import { forwardRef, useEffect, useImperativeHandle, useRef, useState } from "react";
import * as THREE from "three";
import { OrbitControls } from "three/examples/jsm/controls/OrbitControls.js";
import { TransformControls } from "three/examples/jsm/controls/TransformControls.js";
import { useTranslation } from "react-i18next";
import { computeLayOnFaceRotation } from "./engine/arrange";
import { computeRotatedMinZ, computeWorldBounds } from "./engine/transformMath";
import {
  LINE_TYPE_COLORS,
  TOOLPATH_LINE_TYPES,
  type BedPlateType,
  type FilamentProfile,
  type PlateSliceOutput,
  type PreviewColorMode,
  type PrinterProfile,
  type SceneObject,
  type TransformMode,
} from "./engine/types";

export type CameraViewPreset = "iso" | "top" | "front" | "back" | "left" | "right" | "bottom" | "fit";

export interface SlicerViewportRef {
  capturePlateThumbnail: (size?: { width: number; height: number }) => Promise<Uint8Array | undefined>;
  resetCamera: (view: CameraViewPreset) => void;
}

interface SlicerViewport3DProps {
  mode: "prepare" | "preview";
  transformMode: TransformMode;
  uniformScale: boolean;
  printer: PrinterProfile;
  bedPlateType: BedPlateType;
  objects: SceneObject[];
  selectedObjectId: string | null;
  filaments: FilamentProfile[];
  activeSlice: PlateSliceOutput | null;
  previewLayer: number;
  previewStepRatio: number;
  previewColorMode: PreviewColorMode;
  showTravel: boolean;
  showOverhangs: boolean;
  onSelectObject: (id: string | null) => void;
  onTransformCommit: (id: string, patch: Partial<SceneObject>) => void;
  onExitLayOnFace: () => void;
  onDropFiles: (files: File[]) => void;
  onContextMenu?: (info: { x: number; y: number; objectId: string | null }) => void;
  onLiveTransform?: (id: string, patch: Partial<SceneObject> | null) => void;
}

const BED_PLATE_COLORS_DARK: Record<BedPlateType, { base: number; grid: number }> = {
  textured_pei: { base: 0x3a3228, grid: 0x6b5c43 },
  smooth_pei: { base: 0x262930, grid: 0x454d5c },
  cool_plate: { base: 0x24303a, grid: 0x405a70 },
  engineering: { base: 0x2b2d30, grid: 0x52575e },
};

const BED_PLATE_COLORS_LIGHT: Record<BedPlateType, { base: number; grid: number }> = {
  textured_pei: { base: 0xdccbb2, grid: 0xa68e6d },
  smooth_pei: { base: 0xd5dbe3, grid: 0x8a97a8 },
  cool_plate: { base: 0xc8d9e6, grid: 0x7093ad },
  engineering: { base: 0xd2d6dc, grid: 0x8c939e },
};

function readIsLightTheme(): boolean {
  if (typeof document === "undefined") return false;
  const attr = document.documentElement.getAttribute("data-theme");
  if (attr === "light") return true;
  if (attr === "dark") return false;
  return typeof window !== "undefined" && Boolean(window.matchMedia?.("(prefers-color-scheme: light)").matches);
}

function getViewportPalette(isLight: boolean) {
  return isLight
    ? {
        clearColor: 0xeef2f6,
        hemiSky: 0xffffff,
        hemiGround: 0x94a3b8,
        hemiIntensity: 1.25,
        dir1Intensity: 0.95,
        dir2Color: 0xcbd5e1,
        dir2Intensity: 0.55,
        gridMinor: 0x94a3b8,
        boxColor: 0x64748b,
        boxOpacity: 0.34,
        decalFill: "rgba(51, 65, 85, 0.78)",
        plates: BED_PLATE_COLORS_LIGHT,
      }
    : {
        clearColor: 0x16191f,
        hemiSky: 0xf8fafc,
        hemiGround: 0x334155,
        hemiIntensity: 1.0,
        dir1Intensity: 0.9,
        dir2Color: 0x94a3b8,
        dir2Intensity: 0.45,
        gridMinor: 0x333945,
        boxColor: 0x3f4756,
        boxOpacity: 0.4,
        decalFill: "rgba(226, 232, 240, 0.72)",
        plates: BED_PLATE_COLORS_DARK,
      };
}

const TRAVEL_TYPE_ID = TOOLPATH_LINE_TYPES.indexOf("travel");
const ROTATE_SNAP_RAD = Math.PI / 12; // 15°

// Precomputed RGB lookup table for line types (zero per-segment THREE.Color allocations)
const LINE_TYPE_RGB = (() => {
  const arr = new Float32Array(TOOLPATH_LINE_TYPES.length * 3);
  const c = new THREE.Color();
  for (let i = 0; i < TOOLPATH_LINE_TYPES.length; i++) {
    c.set(LINE_TYPE_COLORS[TOOLPATH_LINE_TYPES[i]]);
    arr[i * 3] = c.r;
    arr[i * 3 + 1] = c.g;
    arr[i * 3 + 2] = c.b;
  }
  return arr;
})();

const SELECTED_EMISSIVE = new THREE.Color(0x1d4ed8);
const HOVER_EMISSIVE = new THREE.Color(0x334155);
const ZERO_EMISSIVE = new THREE.Color(0x000000);
const OUT_OF_BOUNDS_COLOR = new THREE.Color(0xef4444);
const SELECTION_BOX_OK = 0x38bdf8;
const SELECTION_BOX_OOB = 0xef4444;

export interface RenderLoopController {
  requestRender: () => void;
  pause: () => void;
  resume: () => void;
  dispose: () => void;
}

export function createCoalescedRenderLoop(
  step: () => boolean,
  schedule: (cb: () => void) => number,
  cancel: (id: number) => void
): RenderLoopController {
  let rafId = 0;
  let isRendering = false;
  let disposed = false;
  let paused = false;

  const frame = () => {
    rafId = 0;
    if (disposed || paused) return;
    isRendering = true;
    let needsNext = false;
    try {
      needsNext = step();
    } finally {
      isRendering = false;
    }
    if (needsNext) {
      requestRender();
    }
  };

  const requestRender = () => {
    if (disposed || paused || isRendering || rafId !== 0) return;
    rafId = schedule(frame);
  };

  return {
    requestRender,
    pause: () => {
      paused = true;
      if (rafId !== 0) {
        cancel(rafId);
        rafId = 0;
      }
    },
    resume: () => {
      if (disposed) return;
      paused = false;
      requestRender();
    },
    dispose: () => {
      disposed = true;
      if (rafId !== 0) {
        cancel(rafId);
        rafId = 0;
      }
    },
  };
}

function canCreateWebGL(): boolean {
  try {
    const canvas = document.createElement("canvas");
    const gl = canvas.getContext("webgl2") || canvas.getContext("webgl");
    if (!gl) return false;
    gl.getExtension("WEBGL_lose_context")?.loseContext();
    canvas.width = 0;
    canvas.height = 0;
    return true;
  } catch {
    return false;
  }
}

function round2(n: number): number {
  return Number(n.toFixed(2));
}

function round3(n: number): number {
  return Number(n.toFixed(3));
}

function round4(n: number): number {
  return Number(n.toFixed(4));
}

interface CachedObjMesh {
  trianglesRef: Float32Array;
  overhangBaked: boolean;
  centerZ: number;
  minZLocal: number;
  geometry: THREE.BufferGeometry;
  material: THREE.MeshStandardMaterial;
  mesh: THREE.Mesh;
}

interface CachedPreviewData {
  sliceRef: PlateSliceOutput;
  extrusionLines: THREE.LineSegments;
  travelLines: THREE.LineSegments;
  extrusionColorAttr: THREE.BufferAttribute;
  extrusionSrcIdx: Uint32Array;
  extrusionLayerOffsets: Uint32Array;
  travelLayerOffsets: Uint32Array;
}

interface DragState {
  objId: string;
  mesh: THREE.Mesh;
  startClientX: number;
  startClientY: number;
  plane: THREE.Plane;
  offsetX: number;
  offsetY: number;
  baseZ: number;
  minZLocal: number;
  moved: boolean;
}

interface GizmoStartState {
  objId: string;
  scale: [number, number, number];
  baseZ: number;
  mirror: [boolean, boolean, boolean];
  centerZ: number;
}

function disposeMaterial(mat: THREE.Material): void {
  const withMap = mat as THREE.Material & { map?: THREE.Texture | null };
  if (withMap.map) {
    withMap.map.dispose();
    withMap.map = null;
  }
  mat.dispose();
}

function disposeGroup(group: THREE.Group): void {
  for (const child of [...group.children]) {
    const obj = child as THREE.Mesh | THREE.LineSegments;
    obj.geometry?.dispose();
    const mat = obj.material;
    if (Array.isArray(mat)) {
      for (const m of mat) disposeMaterial(m);
    } else if (mat) {
      disposeMaterial(mat);
    }
    group.remove(child);
  }
}

function createFrontDecalTexture(bedWidth: number, bedDepth: number, isLight = false): THREE.CanvasTexture | null {
  if (typeof document === "undefined") return null;
  const canvas = document.createElement("canvas");
  canvas.width = 512;
  canvas.height = 64;
  const ctx = canvas.getContext("2d");
  if (!ctx) return null;
  ctx.clearRect(0, 0, canvas.width, canvas.height);
  ctx.fillStyle = getViewportPalette(isLight).decalFill;
  ctx.font = "600 22px system-ui, -apple-system, sans-serif";
  ctx.textAlign = "center";
  ctx.textBaseline = "middle";
  ctx.fillText(`▲ FRONT   ·   ${bedWidth} × ${bedDepth} mm`, canvas.width / 2, canvas.height / 2);
  const tex = new THREE.CanvasTexture(canvas);
  tex.colorSpace = THREE.SRGBColorSpace;
  tex.needsUpdate = true;
  return tex;
}

function createBoxEdgesGeometry(): THREE.BufferGeometry {
  // 12 edges (24 vertices) updated in-place to match any AABB
  const arr = new Float32Array(24 * 3);
  const geo = new THREE.BufferGeometry();
  geo.setAttribute("position", new THREE.BufferAttribute(arr, 3));
  return geo;
}

function writeBoxEdges(
  line: THREE.LineSegments,
  minX: number,
  minY: number,
  minZ: number,
  maxX: number,
  maxY: number,
  maxZ: number
): void {
  const attr = line.geometry.getAttribute("position") as THREE.BufferAttribute;
  const a = attr.array as Float32Array;
  const p = [
    // Bottom face
    minX, minY, minZ, maxX, minY, minZ,
    maxX, minY, minZ, maxX, maxY, minZ,
    maxX, maxY, minZ, minX, maxY, minZ,
    minX, maxY, minZ, minX, minY, minZ,
    // Top face
    minX, minY, maxZ, maxX, minY, maxZ,
    maxX, minY, maxZ, maxX, maxY, maxZ,
    maxX, maxY, maxZ, minX, maxY, maxZ,
    minX, maxY, maxZ, minX, minY, maxZ,
    // Vertical pillars
    minX, minY, minZ, minX, minY, maxZ,
    maxX, minY, minZ, maxX, minY, maxZ,
    maxX, maxY, minZ, maxX, maxY, maxZ,
    minX, maxY, minZ, minX, maxY, maxZ,
  ];
  a.set(p);
  attr.needsUpdate = true;
}

export const SlicerViewport3D = forwardRef<SlicerViewportRef, SlicerViewport3DProps>(
  function SlicerViewport3D(props, ref) {
    const { t } = useTranslation("slicer");
    const {
      mode,
      transformMode,
      uniformScale,
      printer,
      bedPlateType,
      objects,
      selectedObjectId,
      filaments,
      activeSlice,
      previewLayer,
      previewStepRatio,
      previewColorMode,
      showTravel,
      showOverhangs,
      onSelectObject,
      onTransformCommit,
      onExitLayOnFace,
      onDropFiles,
      onContextMenu,
      onLiveTransform,
    } = props;

    const containerRef = useRef<HTMLDivElement>(null);
    const [webglSupported] = useState<boolean>(() =>
      typeof document !== "undefined" ? canCreateWebGL() : false
    );
    const [dragOver, setDragOver] = useState(false);
    const [isLightTheme, setIsLightTheme] = useState<boolean>(() => readIsLightTheme());

    useEffect(() => {
      if (typeof document === "undefined") return;
      const sync = () => setIsLightTheme(readIsLightTheme());
      sync();
      const observer = new MutationObserver(sync);
      observer.observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });
      const mq = typeof window !== "undefined" ? window.matchMedia?.("(prefers-color-scheme: light)") : undefined;
      mq?.addEventListener?.("change", sync);
      return () => {
        observer.disconnect();
        mq?.removeEventListener?.("change", sync);
      };
    }, []);

    const threeRef = useRef<{
      renderer: THREE.WebGLRenderer;
      scene: THREE.Scene;
      camera: THREE.PerspectiveCamera;
      orbit: OrbitControls;
      gizmo: TransformControls;
      hemi: THREE.HemisphereLight;
      dir1: THREE.DirectionalLight;
      dir2: THREE.DirectionalLight;
      bedGroup: THREE.Group;
      modelGroup: THREE.Group;
      previewGroup: THREE.Group;
      selectionBox: THREE.LineSegments;
      layFaceMesh: THREE.Mesh;
      layFaceArrow: THREE.ArrowHelper;
      objCache: Map<string, CachedObjMesh>;
      previewCache: CachedPreviewData | null;
      requestRender: () => void;
      updateSelectionBox: (objId: string | null) => void;
      hoveredObjId: string | null;
      updateHoverEmissive: () => void;
      applyCameraPreset: (view: CameraViewPreset) => void;
    } | null>(null);

    const callbacksRef = useRef({
      onSelectObject,
      onTransformCommit,
      onExitLayOnFace,
      onContextMenu,
      onLiveTransform,
      transformMode,
      uniformScale,
      mode,
      objects,
      selectedObjectId,
      printer,
    });
    callbacksRef.current = {
      onSelectObject,
      onTransformCommit,
      onExitLayOnFace,
      onContextMenu,
      onLiveTransform,
      transformMode,
      uniformScale,
      mode,
      objects,
      selectedObjectId,
      printer,
    };

    const wasGizmoDraggingRef = useRef(false);
    const shiftHeldRef = useRef(false);

    useImperativeHandle(ref, () => ({
      capturePlateThumbnail: async (size) => {
        const ctx = threeRef.current;
        if (!ctx) return undefined;
        const { renderer, scene, camera, modelGroup, previewGroup, gizmo, selectionBox, layFaceMesh, layFaceArrow } = ctx;
        const prevModeVis = modelGroup.visible;
        const prevPrevVis = previewGroup.visible;
        const gizmoHelper = gizmo.getHelper();
        const prevGizmoVis = gizmoHelper.visible;
        const prevSelVis = selectionBox.visible;
        const prevFaceVis = layFaceMesh.visible;
        const prevArrowVis = layFaceArrow.visible;
        modelGroup.visible = true;
        previewGroup.visible = false;
        gizmoHelper.visible = false;
        selectionBox.visible = false;
        layFaceMesh.visible = false;
        layFaceArrow.visible = false;
        renderer.render(scene, camera);
        let dataUrl: string;
        const thumbW = Math.max(1, Math.round(size?.width ?? 256));
        const thumbH = Math.max(1, Math.round(size?.height ?? 256));
        const offscreen = document.createElement("canvas");
        offscreen.width = thumbW;
        offscreen.height = thumbH;
        const offCtx = offscreen.getContext("2d");
        if (offCtx) {
          offCtx.fillStyle = "#0f172a";
          offCtx.fillRect(0, 0, thumbW, thumbH);
          const src = renderer.domElement;
          const sw = src.width || thumbW;
          const sh = src.height || thumbH;
          const scale = Math.min(thumbW / sw, thumbH / sh);
          const dw = sw * scale;
          const dh = sh * scale;
          offCtx.drawImage(src, (thumbW - dw) / 2, (thumbH - dh) / 2, dw, dh);
          dataUrl = offscreen.toDataURL("image/png");
        } else {
          dataUrl = renderer.domElement.toDataURL("image/png");
        }
        modelGroup.visible = prevModeVis;
        previewGroup.visible = prevPrevVis;
        gizmoHelper.visible = prevGizmoVis;
        selectionBox.visible = prevSelVis;
        layFaceMesh.visible = prevFaceVis;
        layFaceArrow.visible = prevArrowVis;
        renderer.render(scene, camera);
        const b64 = dataUrl.split(",")[1];
        if (!b64) return undefined;
        const bin = atob(b64);
        const out = new Uint8Array(bin.length);
        for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
        return out;
      },
      resetCamera: (view) => {
        threeRef.current?.applyCameraPreset(view);
      },
    }));

    // Mount Three.js scene once with coalesced ON-DEMAND rendering (0% idle GPU!)
    useEffect(() => {
      if (!webglSupported || !containerRef.current) return;
      const el = containerRef.current;
      const width = Math.max(300, el.clientWidth);
      const height = Math.max(240, el.clientHeight);

      let renderer: THREE.WebGLRenderer;
      try {
        renderer = new THREE.WebGLRenderer({ antialias: true });
      } catch {
        return;
      }
      renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, 2));
      renderer.domElement.style.position = "absolute";
      renderer.domElement.style.inset = "0";
      renderer.domElement.style.width = "100%";
      renderer.domElement.style.height = "100%";
      renderer.domElement.style.display = "block";
      renderer.setSize(width, height, false);
      const initialPalette = getViewportPalette(readIsLightTheme());
      renderer.setClearColor(initialPalette.clearColor, 1);
      el.appendChild(renderer.domElement);

      const scene = new THREE.Scene();
      const camera = new THREE.PerspectiveCamera(42, width / height, 1, 5000);
      camera.up.set(0, 0, 1);
      camera.position.set(240, -280, 230);

      const orbit = new OrbitControls(camera, renderer.domElement);
      orbit.enableDamping = true;
      orbit.dampingFactor = 0.08;
      orbit.zoomToCursor = true;
      orbit.mouseButtons = {
        LEFT: THREE.MOUSE.ROTATE,
        MIDDLE: THREE.MOUSE.PAN,
        RIGHT: THREE.MOUSE.PAN,
      };
      orbit.minDistance = 25;
      orbit.maxDistance = Math.max(callbacksRef.current.printer.bedWidth, callbacksRef.current.printer.bedDepth) * 6;
      orbit.target.set(0, 0, 20);
      orbit.update();

      const prevCamPos = camera.position.clone();
      const prevCamQuat = camera.quaternion.clone();

      const renderLoop = createCoalescedRenderLoop(
        () => {
          prevCamPos.copy(camera.position);
          prevCamQuat.copy(camera.quaternion);
          orbit.update();
          renderer.render(scene, camera);
          // Keep scheduling frames only while damping inertia is still moving the camera.
          const posDelta = prevCamPos.distanceToSquared(camera.position);
          const quatDelta = 1 - Math.abs(prevCamQuat.dot(camera.quaternion));
          return posDelta > 1e-6 || quatDelta > 1e-7;
        },
        (cb) => requestAnimationFrame(cb),
        (id) => cancelAnimationFrame(id)
      );
      const requestRender = renderLoop.requestRender;

      orbit.addEventListener("change", requestRender);

      const gizmo = new TransformControls(camera, renderer.domElement);
      gizmo.setSize(0.85);
      gizmo.addEventListener("change", requestRender);

      const hemi = new THREE.HemisphereLight(initialPalette.hemiSky, initialPalette.hemiGround, initialPalette.hemiIntensity);
      hemi.position.set(0, 0, 500);
      scene.add(hemi);
      const dir1 = new THREE.DirectionalLight(0xffffff, initialPalette.dir1Intensity);
      dir1.position.set(220, -240, 380);
      scene.add(dir1);
      const dir2 = new THREE.DirectionalLight(initialPalette.dir2Color, initialPalette.dir2Intensity);
      dir2.position.set(-220, 260, 180);
      scene.add(dir2);

      const bedGroup = new THREE.Group();
      const modelGroup = new THREE.Group();
      const previewGroup = new THREE.Group();
      const objCache = new Map<string, CachedObjMesh>();

      // Selection bounding-box wireframe
      const selectionBox = new THREE.LineSegments(
        createBoxEdgesGeometry(),
        new THREE.LineBasicMaterial({ color: SELECTION_BOX_OK, transparent: true, opacity: 0.9 })
      );
      selectionBox.visible = false;
      selectionBox.frustumCulled = false;

      // Lay-on-face coplanar highlight overlay + outward normal arrow
      const layFaceGeo = new THREE.BufferGeometry();
      const layFaceMat = new THREE.MeshBasicMaterial({
        color: 0x38bdf8,
        transparent: true,
        opacity: 0.45,
        side: THREE.DoubleSide,
        depthTest: true,
        polygonOffset: true,
        polygonOffsetFactor: -1,
        polygonOffsetUnits: -1,
      });
      const layFaceMesh = new THREE.Mesh(layFaceGeo, layFaceMat);
      layFaceMesh.visible = false;
      layFaceMesh.renderOrder = 2;

      const layFaceArrow = new THREE.ArrowHelper(
        new THREE.Vector3(0, 0, -1),
        new THREE.Vector3(0, 0, 0),
        22,
        0x38bdf8,
        6,
        3.5
      );
      layFaceArrow.visible = false;

      scene.add(bedGroup, modelGroup, previewGroup, selectionBox, layFaceMesh, layFaceArrow, gizmo.getHelper());

      const updateSelectionBox = (objId: string | null) => {
        if (callbacksRef.current.mode !== "prepare" || !objId) {
          selectionBox.visible = false;
          return;
        }
        const cached = objCache.get(objId);
        if (!cached || !cached.mesh.visible) {
          selectionBox.visible = false;
          return;
        }
        cached.mesh.updateMatrixWorld(true);
        const box = new THREE.Box3().setFromObject(cached.mesh);
        if (box.isEmpty()) {
          selectionBox.visible = false;
          return;
        }
        const hw = callbacksRef.current.printer.bedWidth * 0.5;
        const hd = callbacksRef.current.printer.bedDepth * 0.5;
        const oob = box.min.x < -hw || box.max.x > hw || box.min.y < -hd || box.max.y > hd;
        (selectionBox.material as THREE.LineBasicMaterial).color.setHex(
          oob ? SELECTION_BOX_OOB : SELECTION_BOX_OK
        );
        writeBoxEdges(selectionBox, box.min.x, box.min.y, box.min.z, box.max.x, box.max.y, box.max.z);
        selectionBox.visible = true;
      };

      const updateHoverEmissive = () => {
        const ctx = threeRef.current;
        if (!ctx) return;
        const selId = callbacksRef.current.selectedObjectId;
        for (const [id, cached] of objCache) {
          if (id === selId) {
            cached.material.emissive.copy(SELECTED_EMISSIVE);
            cached.material.emissiveIntensity = 0.25;
          } else if (id === ctx.hoveredObjId && callbacksRef.current.mode === "prepare") {
            cached.material.emissive.copy(HOVER_EMISSIVE);
            cached.material.emissiveIntensity = 0.32;
          } else {
            cached.material.emissive.copy(ZERO_EMISSIVE);
            cached.material.emissiveIntensity = 0;
          }
        }
      };

      const applyCameraPreset = (view: CameraViewPreset) => {
        const pr = callbacksRef.current.printer;
        const d = Math.max(pr.bedWidth, pr.bedDepth) * 1.45;
        if (view === "fit") {
          const box = new THREE.Box3();
          const selId = callbacksRef.current.selectedObjectId;
          if (callbacksRef.current.mode === "prepare" && selId) {
            const cached = objCache.get(selId);
            if (cached && cached.mesh.visible) {
              cached.mesh.updateMatrixWorld(true);
              box.setFromObject(cached.mesh);
            }
          }
          if (box.isEmpty() && callbacksRef.current.mode === "prepare") {
            for (const cached of objCache.values()) {
              if (cached.mesh.visible) {
                cached.mesh.updateMatrixWorld(true);
                box.expandByObject(cached.mesh);
              }
            }
          }
          if (box.isEmpty() && callbacksRef.current.mode === "preview" && previewGroup.visible) {
            box.setFromObject(previewGroup);
          }
          if (box.isEmpty()) {
            box.set(
              new THREE.Vector3(-pr.bedWidth * 0.5, -pr.bedDepth * 0.5, 0),
              new THREE.Vector3(pr.bedWidth * 0.5, pr.bedDepth * 0.5, Math.min(pr.bedHeight, 120))
            );
          }
          const sphere = new THREE.Sphere();
          box.getBoundingSphere(sphere);
          const radius = Math.max(12, sphere.radius);
          const fovRad = THREE.MathUtils.degToRad(camera.fov * 0.5);
          const dist = Math.max(40, (radius / Math.sin(fovRad)) * 1.35);
          const dir = camera.position.clone().sub(orbit.target);
          if (dir.lengthSq() < 1e-4) dir.set(0.72, -0.85, 0.7);
          dir.normalize();
          orbit.target.copy(sphere.center);
          camera.position.copy(sphere.center).addScaledVector(dir, dist);
          orbit.update();
          requestRender();
          return;
        }

        if (view === "top") camera.position.set(0, -0.01, d);
        else if (view === "bottom") camera.position.set(0, -0.01, -d);
        else if (view === "front") camera.position.set(0, -d, 60);
        else if (view === "back") camera.position.set(0, d, 60);
        else if (view === "left") camera.position.set(-d, 0, 60);
        else if (view === "right") camera.position.set(d, 0, 60);
        else camera.position.set(d * 0.72, -d * 0.85, d * 0.7);
        orbit.target.set(0, 0, 20);
        orbit.update();
        requestRender();
      };

      let gizmoStart: GizmoStartState | null = null;
      let dragState: DragState | null = null;

      const onGizmoDraggingChanged = (ev: { value?: unknown }) => {
        const dragging = Boolean(ev.value);
        orbit.enabled = !dragging;
        if (dragging) {
          wasGizmoDraggingRef.current = true;
          dragState = null;
          const attached = gizmo.object as THREE.Mesh | undefined;
          const objId = attached?.userData?.objId as string | undefined;
          const curObj = callbacksRef.current.objects.find((o) => o.id === objId);
          const cached = objId ? objCache.get(objId) : undefined;
          if (attached && curObj && cached) {
            gizmoStart = {
              objId: curObj.id,
              scale: [
                Math.max(0.05, Math.abs(curObj.scale[0])),
                Math.max(0.05, Math.abs(curObj.scale[1])),
                Math.max(0.05, Math.abs(curObj.scale[2])),
              ],
              baseZ: Math.max(0, curObj.position[2]),
              mirror: [...curObj.mirror] as [boolean, boolean, boolean],
              centerZ: cached.centerZ,
            };
          } else {
            gizmoStart = null;
          }
        } else {
          callbacksRef.current.onLiveTransform?.("", null);
        }
        requestRender();
      };

      const onGizmoObjectChange = () => {
        const attached = gizmo.object as THREE.Mesh | undefined;
        const objId = attached?.userData?.objId as string | undefined;
        if (!attached || !objId || !gizmoStart || gizmoStart.objId !== objId) return;
        const curObj = callbacksRef.current.objects.find((o) => o.id === objId);
        if (!curObj) return;

        const tMode = callbacksRef.current.transformMode;
        const signX = gizmoStart.mirror[0] ? -1 : 1;
        const signY = gizmoStart.mirror[1] ? -1 : 1;
        const signZ = gizmoStart.mirror[2] ? -1 : 1;

        let absSX = Math.max(0.05, Math.abs(attached.scale.x));
        let absSY = Math.max(0.05, Math.abs(attached.scale.y));
        let absSZ = Math.max(0.05, Math.abs(attached.scale.z));

        if (tMode === "scale" && callbacksRef.current.uniformScale) {
          const rx = absSX / gizmoStart.scale[0];
          const ry = absSY / gizmoStart.scale[1];
          const rz = absSZ / gizmoStart.scale[2];
          const dx = Math.abs(rx - 1);
          const dy = Math.abs(ry - 1);
          const dz = Math.abs(rz - 1);
          const ratio = dx >= dy && dx >= dz ? rx : dy >= dz ? ry : rz;
          absSX = Math.max(0.05, gizmoStart.scale[0] * ratio);
          absSY = Math.max(0.05, gizmoStart.scale[1] * ratio);
          absSZ = Math.max(0.05, gizmoStart.scale[2] * ratio);
          attached.scale.set(absSX * signX, absSY * signY, absSZ * signZ);
        } else if (tMode === "scale") {
          attached.scale.set(absSX * signX, absSY * signY, absSZ * signZ);
        }

        const minZLocal = computeRotatedMinZ(
          curObj.triangles,
          gizmoStart.centerZ,
          [attached.rotation.x, attached.rotation.y, attached.rotation.z],
          [absSX, absSY, absSZ],
          gizmoStart.mirror
        );

        if (tMode === "rotate" || tMode === "scale") {
          attached.position.z = gizmoStart.baseZ - minZLocal;
        } else if (tMode === "translate") {
          attached.position.z = Math.max(-minZLocal, attached.position.z);
        }

        updateSelectionBox(objId);
        callbacksRef.current.onLiveTransform?.(objId, {
          position: [round2(attached.position.x), round2(attached.position.y), Math.max(0, round2(attached.position.z + minZLocal))],
          rotation: [round4(attached.rotation.x), round4(attached.rotation.y), round4(attached.rotation.z)],
          scale: [round3(absSX), round3(absSY), round3(absSZ)],
        });
        requestRender();
      };

      const onGizmoMouseUp = () => {
        const attached = gizmo.object as THREE.Mesh | undefined;
        const objId = attached?.userData?.objId as string | undefined;
        const curObj = callbacksRef.current.objects.find((o) => o.id === objId);
        const cached = objId ? objCache.get(objId) : undefined;
        if (!attached || !objId || !curObj || !cached) {
          gizmoStart = null;
          return;
        }
        const absSX = Math.max(0.05, Math.abs(attached.scale.x));
        const absSY = Math.max(0.05, Math.abs(attached.scale.y));
        const absSZ = Math.max(0.05, Math.abs(attached.scale.z));
        const minZLocal = computeRotatedMinZ(
          curObj.triangles,
          cached.centerZ,
          [attached.rotation.x, attached.rotation.y, attached.rotation.z],
          [absSX, absSY, absSZ],
          curObj.mirror
        );
        cached.minZLocal = minZLocal;
        const baseZ = Math.max(0, round2(attached.position.z + minZLocal));
        attached.position.z = baseZ - minZLocal;
        gizmoStart = null;
        callbacksRef.current.onLiveTransform?.(objId, null);
        callbacksRef.current.onTransformCommit(objId, {
          position: [round2(attached.position.x), round2(attached.position.y), baseZ],
          rotation: [round4(attached.rotation.x), round4(attached.rotation.y), round4(attached.rotation.z)],
          scale: [round3(absSX), round3(absSY), round3(absSZ)],
        });
      };

      gizmo.addEventListener("dragging-changed", onGizmoDraggingChanged);
      gizmo.addEventListener("objectChange", onGizmoObjectChange);
      gizmo.addEventListener("mouseUp", onGizmoMouseUp);

      const raycaster = new THREE.Raycaster();
      const pointer = new THREE.Vector2();
      const hitPt = new THREE.Vector3();
      const tempNormal = new THREE.Vector3();
      const tempV = new THREE.Vector3();
      const tempCross1 = new THREE.Vector3();
      const tempCross2 = new THREE.Vector3();
      const tempFaceNormal = new THREE.Vector3();
      const v0 = new THREE.Vector3();
      const v1 = new THREE.Vector3();
      const v2 = new THREE.Vector3();
      let downPos = { x: 0, y: 0, button: 0 };

      const setPointerFromEvent = (ev: PointerEvent | MouseEvent) => {
        const rect = renderer.domElement.getBoundingClientRect();
        pointer.x = ((ev.clientX - rect.left) / rect.width) * 2 - 1;
        pointer.y = -((ev.clientY - rect.top) / rect.height) * 2 + 1;
      };

      const computeWorldHitNormal = (hit: THREE.Intersection): THREE.Vector3 => {
        const out = new THREE.Vector3(0, 0, -1);
        if (!hit.face) return out;
        out.copy(hit.face.normal).transformDirection(hit.object.matrixWorld).normalize();
        if (hit.object.matrixWorld.determinant() < 0) {
          out.negate();
        }
        return out;
      };

      const hideLayHighlight = () => {
        if (layFaceMesh.visible || layFaceArrow.visible) {
          layFaceMesh.visible = false;
          layFaceArrow.visible = false;
          requestRender();
        }
      };

      const updateLayFaceHighlight = (hit: THREE.Intersection) => {
        const mesh = hit.object as THREE.Mesh;
        if (!hit.face) {
          hideLayHighlight();
          return;
        }
        const posAttr = mesh.geometry.getAttribute("position") as THREE.BufferAttribute | undefined;
        if (!posAttr) {
          hideLayHighlight();
          return;
        }
        mesh.updateMatrixWorld(true);
        const worldNormal = computeWorldHitNormal(hit);
        const hitPlaneD = worldNormal.dot(hit.point);

        const maxTris = Math.min(3000, Math.floor(posAttr.count / 3));
        const verts: number[] = [];
        const matW = mesh.matrixWorld;
        const flip = matW.determinant() < 0;

        for (let tIdx = 0; tIdx < maxTris; tIdx++) {
          const i0 = tIdx * 3;
          v0.fromBufferAttribute(posAttr, i0).applyMatrix4(matW);
          v1.fromBufferAttribute(posAttr, i0 + 1).applyMatrix4(matW);
          v2.fromBufferAttribute(posAttr, i0 + 2).applyMatrix4(matW);
          tempCross1.subVectors(v1, v0);
          tempCross2.subVectors(v2, v0);
          tempFaceNormal.crossVectors(tempCross1, tempCross2);
          const len = tempFaceNormal.length();
          if (len < 1e-8) continue;
          tempFaceNormal.divideScalar(len);
          if (flip) tempFaceNormal.negate();
          if (tempFaceNormal.dot(worldNormal) > 0.996 && Math.abs(worldNormal.dot(v0) - hitPlaneD) < 0.15) {
            tempV.copy(v0).addScaledVector(worldNormal, 0.08);
            verts.push(tempV.x, tempV.y, tempV.z);
            tempV.copy(v1).addScaledVector(worldNormal, 0.08);
            verts.push(tempV.x, tempV.y, tempV.z);
            tempV.copy(v2).addScaledVector(worldNormal, 0.08);
            verts.push(tempV.x, tempV.y, tempV.z);
          }
        }

        if (verts.length < 9) {
          hideLayHighlight();
          return;
        }

        layFaceMesh.geometry.dispose();
        const geo = new THREE.BufferGeometry();
        geo.setAttribute("position", new THREE.Float32BufferAttribute(verts, 3));
        layFaceMesh.geometry = geo;
        layFaceMesh.visible = true;

        layFaceArrow.position.copy(hit.point).addScaledVector(worldNormal, 0.5);
        layFaceArrow.setDirection(worldNormal);
        layFaceArrow.visible = true;
        requestRender();
      };

      const onPointerDown = (ev: PointerEvent) => {
        downPos = { x: ev.clientX, y: ev.clientY, button: ev.button };
        if (callbacksRef.current.mode !== "prepare") return;
        if (ev.button !== 0) return;
        if (gizmo.axis !== null) return;
        if (callbacksRef.current.transformMode === "lay_on_face") return;

        setPointerFromEvent(ev);
        raycaster.setFromCamera(pointer, camera);
        const visibleMeshes = modelGroup.children.filter((c) => c.visible);
        const hits = raycaster.intersectObjects(visibleMeshes, false);
        if (hits.length === 0) return;

        const hit = hits[0];
        const objId = hit.object.userData?.objId as string | undefined;
        if (!objId) return;
        const curObj = callbacksRef.current.objects.find((o) => o.id === objId);
        const cached = objCache.get(objId);
        if (!curObj || !cached) return;

        callbacksRef.current.onSelectObject(objId);
        orbit.enabled = false;

        const plane = new THREE.Plane(new THREE.Vector3(0, 0, 1), -hit.point.z);
        const offsetX = hit.object.position.x - hit.point.x;
        const offsetY = hit.object.position.y - hit.point.y;
        dragState = {
          objId,
          mesh: hit.object as THREE.Mesh,
          startClientX: ev.clientX,
          startClientY: ev.clientY,
          plane,
          offsetX,
          offsetY,
          baseZ: Math.max(0, curObj.position[2]),
          minZLocal: cached.minZLocal,
          moved: false,
        };
      };

      const onPointerMove = (ev: PointerEvent) => {
        if (dragState) {
          const dist = Math.hypot(ev.clientX - dragState.startClientX, ev.clientY - dragState.startClientY);
          if (!dragState.moved && dist <= 3) return;
          dragState.moved = true;
          renderer.domElement.style.cursor = "grabbing";
          setPointerFromEvent(ev);
          raycaster.setFromCamera(pointer, camera);
          if (raycaster.ray.intersectPlane(dragState.plane, hitPt)) {
            let nx = hitPt.x + dragState.offsetX;
            let ny = hitPt.y + dragState.offsetY;
            if (ev.shiftKey) {
              nx = Math.round(nx / 5) * 5;
              ny = Math.round(ny / 5) * 5;
            } else if (Math.hypot(nx, ny) < 2.5) {
              nx = 0;
              ny = 0;
            }
            dragState.mesh.position.x = nx;
            dragState.mesh.position.y = ny;
            updateSelectionBox(dragState.objId);
            callbacksRef.current.onLiveTransform?.(dragState.objId, {
              position: [round2(nx), round2(ny), dragState.baseZ],
            });
            requestRender();
          }
          return;
        }

        if (callbacksRef.current.mode !== "prepare") {
          hideLayHighlight();
          renderer.domElement.style.cursor = "default";
          return;
        }

        if (gizmo.axis !== null) {
          hideLayHighlight();
          renderer.domElement.style.cursor = "pointer";
          return;
        }

        setPointerFromEvent(ev);
        raycaster.setFromCamera(pointer, camera);
        const visibleMeshes = modelGroup.children.filter((c) => c.visible);
        const hits = raycaster.intersectObjects(visibleMeshes, false);

        if (callbacksRef.current.transformMode === "lay_on_face") {
          renderer.domElement.style.cursor = "crosshair";
          if (hits.length > 0) updateLayFaceHighlight(hits[0]);
          else hideLayHighlight();
          return;
        }

        hideLayHighlight();
        const nextHover = hits.length > 0 ? ((hits[0].object.userData?.objId as string | undefined) ?? null) : null;
        renderer.domElement.style.cursor = nextHover ? "grab" : "default";
        const ctx = threeRef.current;
        if (ctx && ctx.hoveredObjId !== nextHover) {
          ctx.hoveredObjId = nextHover;
          updateHoverEmissive();
          requestRender();
        }
      };

      const finishPointer = (ev: PointerEvent, cancelled: boolean) => {
        if (dragState) {
          const finished = dragState;
          dragState = null;
          orbit.enabled = true;
          renderer.domElement.style.cursor = "grab";
          callbacksRef.current.onLiveTransform?.(finished.objId, null);
          if (finished.moved && !cancelled) {
            callbacksRef.current.onTransformCommit(finished.objId, {
              position: [round2(finished.mesh.position.x), round2(finished.mesh.position.y), finished.baseZ],
            });
          }
          return;
        }

        if (wasGizmoDraggingRef.current) {
          wasGizmoDraggingRef.current = false;
          return;
        }

        if (cancelled) return;
        const moved = Math.hypot(ev.clientX - downPos.x, ev.clientY - downPos.y);
        if (moved > 5) return;

        // Right-click context menu
        if (ev.button === 2) {
          if (!callbacksRef.current.onContextMenu) return;
          const rect = renderer.domElement.getBoundingClientRect();
          setPointerFromEvent(ev);
          raycaster.setFromCamera(pointer, camera);
          let hitObjId: string | null = null;
          if (callbacksRef.current.mode === "prepare") {
            const visibleMeshes = modelGroup.children.filter((c) => c.visible);
            const hits = raycaster.intersectObjects(visibleMeshes, false);
            if (hits.length > 0) {
              hitObjId = (hits[0].object.userData?.objId as string | undefined) ?? null;
              if (hitObjId) callbacksRef.current.onSelectObject(hitObjId);
            }
          }
          callbacksRef.current.onContextMenu({
            x: ev.clientX - rect.left,
            y: ev.clientY - rect.top,
            objectId: hitObjId,
          });
          return;
        }

        if (callbacksRef.current.mode !== "prepare" || ev.button !== 0) return;

        setPointerFromEvent(ev);
        raycaster.setFromCamera(pointer, camera);
        const visibleMeshes = modelGroup.children.filter((c) => c.visible);
        const hits = raycaster.intersectObjects(visibleMeshes, false);
        if (hits.length === 0) {
          callbacksRef.current.onSelectObject(null);
          return;
        }
        const hit = hits[0];
        const objId = hit.object.userData?.objId as string | undefined;
        if (!objId) return;
        callbacksRef.current.onSelectObject(objId);

        if (callbacksRef.current.transformMode === "lay_on_face" && hit.face) {
          const curObj = callbacksRef.current.objects.find((o) => o.id === objId);
          if (!curObj) return;
          tempNormal.copy(computeWorldHitNormal(hit));
          const rot = computeLayOnFaceRotation([tempNormal.x, tempNormal.y, tempNormal.z], curObj.rotation);
          callbacksRef.current.onTransformCommit(objId, {
            rotation: rot,
            position: [curObj.position[0], curObj.position[1], 0],
          });
          hideLayHighlight();
          callbacksRef.current.onExitLayOnFace();
        }
      };

      const onPointerUp = (ev: PointerEvent) => finishPointer(ev, false);
      const onPointerCancel = (ev: PointerEvent) => finishPointer(ev, true);

      const onContextMenuDom = (ev: MouseEvent) => {
        ev.preventDefault();
      };

      let fitTimerId: number | null = null;

      const onDblClick = (ev: MouseEvent) => {
        if (callbacksRef.current.mode === "prepare") {
          setPointerFromEvent(ev);
          raycaster.setFromCamera(pointer, camera);
          const visibleMeshes = modelGroup.children.filter((c) => c.visible);
          const hits = raycaster.intersectObjects(visibleMeshes, false);
          if (hits.length > 0) {
            const objId = hits[0].object.userData?.objId as string | undefined;
            if (objId) {
              callbacksRef.current.onSelectObject(objId);
              if (fitTimerId !== null) window.clearTimeout(fitTimerId);
              // Delay fit slightly so selection box updates with selectedObjectId
              fitTimerId = window.setTimeout(() => {
                fitTimerId = null;
                applyCameraPreset("fit");
              }, 0);
              return;
            }
          }
        }
        applyCameraPreset("iso");
      };

      const onKeyDown = (ev: KeyboardEvent) => {
        if (ev.key === "Shift") {
          shiftHeldRef.current = true;
          if (callbacksRef.current.transformMode === "rotate") {
            gizmo.setRotationSnap(null);
          }
        }
      };
      const onKeyUp = (ev: KeyboardEvent) => {
        if (ev.key === "Shift") {
          shiftHeldRef.current = false;
          if (callbacksRef.current.transformMode === "rotate") {
            gizmo.setRotationSnap(ROTATE_SNAP_RAD);
          }
        }
      };

      const onContextLost = (ev: Event) => {
        ev.preventDefault();
        renderLoop.pause();
      };
      const onContextRestored = () => {
        renderLoop.resume();
      };

      renderer.domElement.addEventListener("pointerdown", onPointerDown);
      renderer.domElement.addEventListener("pointermove", onPointerMove);
      renderer.domElement.addEventListener("pointerup", onPointerUp);
      renderer.domElement.addEventListener("pointercancel", onPointerCancel);
      renderer.domElement.addEventListener("contextmenu", onContextMenuDom);
      renderer.domElement.addEventListener("dblclick", onDblClick);
      renderer.domElement.addEventListener("webglcontextlost", onContextLost);
      renderer.domElement.addEventListener("webglcontextrestored", onContextRestored);
      window.addEventListener("keydown", onKeyDown);
      window.addEventListener("keyup", onKeyUp);

      threeRef.current = {
        renderer,
        scene,
        camera,
        orbit,
        gizmo,
        hemi,
        dir1,
        dir2,
        bedGroup,
        modelGroup,
        previewGroup,
        selectionBox,
        layFaceMesh,
        layFaceArrow,
        objCache,
        previewCache: null,
        requestRender,
        updateSelectionBox,
        hoveredObjId: null,
        updateHoverEmissive,
        applyCameraPreset,
      };

      let lastW = width;
      let lastH = height;
      const resizeObs = new ResizeObserver(() => {
        if (!containerRef.current) return;
        const w = Math.max(100, containerRef.current.clientWidth);
        const h = Math.max(100, containerRef.current.clientHeight);
        if (w === lastW && h === lastH) return;
        lastW = w;
        lastH = h;
        camera.aspect = w / h;
        camera.updateProjectionMatrix();
        renderer.setSize(w, h, false);
        requestRender();
      });
      resizeObs.observe(el);

      requestRender();

      return () => {
        renderLoop.dispose();
        if (fitTimerId !== null) {
          window.clearTimeout(fitTimerId);
          fitTimerId = null;
        }
        resizeObs.disconnect();
        orbit.removeEventListener("change", requestRender);
        gizmo.removeEventListener("change", requestRender);
        gizmo.removeEventListener("dragging-changed", onGizmoDraggingChanged);
        gizmo.removeEventListener("objectChange", onGizmoObjectChange);
        gizmo.removeEventListener("mouseUp", onGizmoMouseUp);
        renderer.domElement.removeEventListener("pointerdown", onPointerDown);
        renderer.domElement.removeEventListener("pointermove", onPointerMove);
        renderer.domElement.removeEventListener("pointerup", onPointerUp);
        renderer.domElement.removeEventListener("pointercancel", onPointerCancel);
        renderer.domElement.removeEventListener("contextmenu", onContextMenuDom);
        renderer.domElement.removeEventListener("dblclick", onDblClick);
        renderer.domElement.removeEventListener("webglcontextlost", onContextLost);
        renderer.domElement.removeEventListener("webglcontextrestored", onContextRestored);
        window.removeEventListener("keydown", onKeyDown);
        window.removeEventListener("keyup", onKeyUp);
        for (const cached of objCache.values()) {
          cached.geometry.dispose();
          cached.material.dispose();
        }
        objCache.clear();
        selectionBox.geometry.dispose();
        disposeMaterial(selectionBox.material as THREE.Material);
        layFaceMesh.geometry.dispose();
        disposeMaterial(layFaceMesh.material as THREE.Material);
        layFaceArrow.dispose();
        disposeGroup(bedGroup);
        disposeGroup(previewGroup);
        gizmo.dispose();
        orbit.dispose();
        renderer.renderLists?.dispose?.();
        renderer.dispose();
        renderer.forceContextLoss();
        if (renderer.domElement.parentNode === el) {
          el.removeChild(renderer.domElement);
        }
        threeRef.current = null;
      };
    }, [webglSupported]);

    // Sync scene clear color & lighting live when app theme toggles
    useEffect(() => {
      const ctx = threeRef.current;
      if (!ctx) return;
      const palette = getViewportPalette(isLightTheme);
      ctx.renderer.setClearColor(palette.clearColor, 1);
      ctx.hemi.color.setHex(palette.hemiSky);
      ctx.hemi.groundColor.setHex(palette.hemiGround);
      ctx.hemi.intensity = palette.hemiIntensity;
      ctx.dir1.intensity = palette.dir1Intensity;
      ctx.dir2.color.setHex(palette.dir2Color);
      ctx.dir2.intensity = palette.dir2Intensity;
      ctx.requestRender();
    }, [isLightTheme]);

    // Rebuild build plate only when printer dimensions, plate surface, or theme changes
    useEffect(() => {
      const ctx = threeRef.current;
      if (!ctx) return;
      disposeGroup(ctx.bedGroup);
      const palette = getViewportPalette(isLightTheme);
      const colors = palette.plates[bedPlateType];
      const w = printer.bedWidth;
      const d = printer.bedDepth;
      const h = printer.bedHeight;
      ctx.orbit.maxDistance = Math.max(w, d) * 6;

      const bedGeo = new THREE.PlaneGeometry(w, d);
      const bedMat = new THREE.MeshStandardMaterial({
        color: colors.base,
        roughness: bedPlateType === "textured_pei" ? 0.85 : 0.45,
        metalness: isLightTheme ? 0.08 : 0.15,
        side: THREE.DoubleSide,
      });
      const bedMesh = new THREE.Mesh(bedGeo, bedMat);
      bedMesh.position.z = -0.15;
      ctx.bedGroup.add(bedMesh);

      const maxDim = Math.max(w, d);
      const grid = new THREE.GridHelper(maxDim, Math.max(8, Math.round(maxDim / 20)), colors.grid, palette.gridMinor);
      grid.rotation.x = Math.PI / 2;
      grid.scale.set(w / maxDim, 1, d / maxDim);
      grid.position.z = 0.02;
      ctx.bedGroup.add(grid);

      const frontTex = createFrontDecalTexture(w, d, isLightTheme);
      if (frontTex) {
        const decalW = Math.min(w * 0.72, 160);
        const decalH = decalW * (64 / 512);
        const decalGeo = new THREE.PlaneGeometry(decalW, decalH);
        const decalMat = new THREE.MeshBasicMaterial({
          map: frontTex,
          transparent: true,
          depthWrite: false,
          side: THREE.DoubleSide,
        });
        const decalMesh = new THREE.Mesh(decalGeo, decalMat);
        decalMesh.position.set(0, -d / 2 - decalH * 0.7, 0.05);
        ctx.bedGroup.add(decalMesh);
      }

      const tmpBox = new THREE.BoxGeometry(w, d, h);
      const boxGeo = new THREE.EdgesGeometry(tmpBox);
      tmpBox.dispose();
      const boxLine = new THREE.LineSegments(
        boxGeo,
        new THREE.LineBasicMaterial({ color: palette.boxColor, transparent: true, opacity: palette.boxOpacity })
      );
      boxLine.position.z = h / 2;
      ctx.bedGroup.add(boxLine);

      const axes = new THREE.AxesHelper(Math.min(w, d) * 0.16);
      axes.position.set(-w / 2, -d / 2, 0.5);
      ctx.bedGroup.add(axes);

      ctx.requestRender();
    }, [printer.bedWidth, printer.bedDepth, printer.bedHeight, bedPlateType, isLightTheme]);

    // Sync scene objects with PERSISTENT BufferGeometry cache & exact Z-centered grounding
    useEffect(() => {
      const ctx = threeRef.current;
      if (!ctx) return;

      const activeIds = new Set<string>();
      const hw = printer.bedWidth * 0.5;
      const hd = printer.bedDepth * 0.5;
      const tempColor = new THREE.Color();

      for (const obj of objects) {
        activeIds.add(obj.id);
        const slot = filaments[obj.filamentSlot] ?? filaments[0];
        tempColor.set(slot?.color ?? "#3b82f6");
        const bounds = computeWorldBounds(obj);

        let entry: CachedObjMesh;
        const existing = ctx.objCache.get(obj.id);
        const needsRebuild =
          !existing || existing.trianglesRef !== obj.triangles || existing.overhangBaked !== showOverhangs;

        if (needsRebuild) {
          if (existing) {
            if (ctx.gizmo.object === existing.mesh) ctx.gizmo.detach();
            ctx.modelGroup.remove(existing.mesh);
            existing.geometry.dispose();
            existing.material.dispose();
          }
          // Copy vertex positions shifted around Z center so rotation pivots naturally without mutating obj.triangles
          const centeredPos = new Float32Array(obj.triangles.length);
          const cz = bounds.centerZ;
          for (let i = 0; i < obj.triangles.length; i += 3) {
            centeredPos[i] = obj.triangles[i];
            centeredPos[i + 1] = obj.triangles[i + 1];
            centeredPos[i + 2] = obj.triangles[i + 2] - cz;
          }
          const geo = new THREE.BufferGeometry();
          geo.setAttribute("position", new THREE.BufferAttribute(centeredPos, 3));
          geo.setAttribute("normal", new THREE.BufferAttribute(obj.normals, 3));
          if (showOverhangs) {
            const cols = new Float32Array(obj.normals.length);
            for (let i = 0; i < obj.normals.length; i += 3) {
              if (obj.normals[i + 2] < -0.5) {
                cols[i] = 0.96;
                cols[i + 1] = 0.25;
                cols[i + 2] = 0.25;
              } else {
                cols[i] = tempColor.r;
                cols[i + 1] = tempColor.g;
                cols[i + 2] = tempColor.b;
              }
            }
            geo.setAttribute("color", new THREE.BufferAttribute(cols, 3));
          }
          const mat = new THREE.MeshStandardMaterial({
            vertexColors: showOverhangs,
            color: showOverhangs ? 0xffffff : tempColor,
            roughness: 0.42,
            metalness: 0.1,
            side: THREE.DoubleSide,
          });
          const mesh = new THREE.Mesh(geo, mat);
          mesh.userData = { objId: obj.id };
          ctx.modelGroup.add(mesh);
          entry = {
            trianglesRef: obj.triangles,
            overhangBaked: showOverhangs,
            centerZ: cz,
            minZLocal: bounds.minZLocal,
            geometry: geo,
            material: mat,
            mesh,
          };
          ctx.objCache.set(obj.id, entry);
        } else {
          entry = existing;
          entry.minZLocal = bounds.minZLocal;
        }

        const isOutOfBounds =
          bounds.min[0] < -hw || bounds.max[0] > hw || bounds.min[1] < -hd || bounds.max[1] > hd;

        entry.mesh.visible = obj.visible;
        entry.mesh.position.set(
          obj.position[0],
          obj.position[1],
          Math.max(0, obj.position[2]) - bounds.minZLocal
        );
        entry.mesh.rotation.set(obj.rotation[0], obj.rotation[1], obj.rotation[2]);
        entry.mesh.scale.set(
          Math.abs(obj.scale[0]) * (obj.mirror[0] ? -1 : 1),
          Math.abs(obj.scale[1]) * (obj.mirror[1] ? -1 : 1),
          Math.abs(obj.scale[2]) * (obj.mirror[2] ? -1 : 1)
        );
        if (!showOverhangs) {
          entry.material.color.copy(isOutOfBounds ? OUT_OF_BOUNDS_COLOR : tempColor);
        }
      }

      // Evict removed objects
      for (const [id, cached] of ctx.objCache) {
        if (!activeIds.has(id)) {
          if (ctx.gizmo.object === cached.mesh) ctx.gizmo.detach();
          ctx.modelGroup.remove(cached.mesh);
          cached.geometry.dispose();
          cached.material.dispose();
          ctx.objCache.delete(id);
          if (ctx.hoveredObjId === id) ctx.hoveredObjId = null;
        }
      }

      ctx.updateHoverEmissive();
      ctx.updateSelectionBox(selectedObjectId);
      ctx.requestRender();
    }, [objects, filaments, selectedObjectId, showOverhangs, printer.bedWidth, printer.bedDepth]);

    // Attach / toggle TransformControls gizmo and rotation snapping
    useEffect(() => {
      const ctx = threeRef.current;
      if (!ctx) return;
      ctx.modelGroup.visible = mode === "prepare";
      ctx.previewGroup.visible = mode === "preview";
      if (mode !== "prepare" || transformMode !== "lay_on_face") {
        ctx.layFaceMesh.visible = false;
        ctx.layFaceArrow.visible = false;
      }
      ctx.updateSelectionBox(selectedObjectId);

      if (mode === "prepare" && selectedObjectId && transformMode !== "lay_on_face") {
        const cached = ctx.objCache.get(selectedObjectId);
        if (cached && cached.mesh.visible) {
          ctx.gizmo.setMode(transformMode);
          ctx.gizmo.setRotationSnap(transformMode === "rotate" && !shiftHeldRef.current ? ROTATE_SNAP_RAD : null);
          ctx.gizmo.attach(cached.mesh);
          ctx.gizmo.getHelper().visible = true;
          ctx.requestRender();
          return;
        }
      }
      ctx.gizmo.detach();
      ctx.gizmo.getHelper().visible = false;
      ctx.requestRender();
    }, [mode, selectedObjectId, transformMode, objects]);

    // Build dual-layer preview geometries (extrusion + travel) ONLY when activeSlice reference changes
    useEffect(() => {
      const ctx = threeRef.current;
      if (!ctx) return;
      disposeGroup(ctx.previewGroup);
      ctx.previewCache = null;

      if (!activeSlice) {
        ctx.requestRender();
        return;
      }

      const { positions, lineTypes, layerOffsets } = activeSlice.preview;
      const segCount = lineTypes.length;
      if (segCount === 0) {
        ctx.requestRender();
        return;
      }

      const layerCount = Math.max(1, layerOffsets.length - 1);
      let extCount = 0;
      let trvCount = 0;
      for (let i = 0; i < segCount; i++) {
        if (lineTypes[i] === TRAVEL_TYPE_ID) trvCount++;
        else extCount++;
      }

      const extPos = new Float32Array(extCount * 6);
      const extColors = new Float32Array(extCount * 6);
      const extSrcIdx = new Uint32Array(extCount);
      const extLayerOffsets = new Uint32Array(layerCount + 1);

      const trvPos = new Float32Array(trvCount * 6);
      const trvLayerOffsets = new Uint32Array(layerCount + 1);

      const hw = activeSlice.bedWidth * 0.5;
      const hd = activeSlice.bedDepth * 0.5;
      let ec = 0;
      let tc = 0;

      for (let li = 0; li < layerCount; li++) {
        extLayerOffsets[li] = ec;
        trvLayerOffsets[li] = tc;
        const start = layerOffsets[li];
        const end = layerOffsets[li + 1];
        for (let i = start; i < end; i++) {
          const p6 = i * 6;
          const x1 = positions[p6] - hw;
          const y1 = positions[p6 + 1] - hd;
          const z1 = positions[p6 + 2];
          const x2 = positions[p6 + 3] - hw;
          const y2 = positions[p6 + 4] - hd;
          const z2 = positions[p6 + 5];

          if (lineTypes[i] === TRAVEL_TYPE_ID) {
            const t6 = tc * 6;
            trvPos[t6] = x1;
            trvPos[t6 + 1] = y1;
            trvPos[t6 + 2] = z1;
            trvPos[t6 + 3] = x2;
            trvPos[t6 + 4] = y2;
            trvPos[t6 + 5] = z2;
            tc++;
          } else {
            const e6 = ec * 6;
            extPos[e6] = x1;
            extPos[e6 + 1] = y1;
            extPos[e6 + 2] = z1;
            extPos[e6 + 3] = x2;
            extPos[e6 + 4] = y2;
            extPos[e6 + 5] = z2;
            extSrcIdx[ec] = i;
            ec++;
          }
        }
      }
      extLayerOffsets[layerCount] = ec;
      trvLayerOffsets[layerCount] = tc;

      const extGeo = new THREE.BufferGeometry();
      extGeo.setAttribute("position", new THREE.BufferAttribute(extPos, 3));
      const extrusionColorAttr = new THREE.BufferAttribute(extColors, 3);
      extGeo.setAttribute("color", extrusionColorAttr);
      const extrusionLines = new THREE.LineSegments(extGeo, new THREE.LineBasicMaterial({ vertexColors: true }));

      const trvGeo = new THREE.BufferGeometry();
      trvGeo.setAttribute("position", new THREE.BufferAttribute(trvPos, 3));
      const travelLines = new THREE.LineSegments(
        trvGeo,
        new THREE.LineBasicMaterial({ color: 0x60a5fa, transparent: true, opacity: 0.7 })
      );
      travelLines.visible = showTravel;

      ctx.previewGroup.add(extrusionLines, travelLines);
      ctx.previewCache = {
        sliceRef: activeSlice,
        extrusionLines,
        travelLines,
        extrusionColorAttr,
        extrusionSrcIdx: extSrcIdx,
        extrusionLayerOffsets: extLayerOffsets,
        travelLayerOffsets: trvLayerOffsets,
      };
      ctx.requestRender();
    }, [activeSlice]);

    // Instant in-place recoloring (zero geometry rebuild, zero THREE.Color allocations per segment)
    useEffect(() => {
      const ctx = threeRef.current;
      const cache = ctx?.previewCache;
      if (!ctx || !cache || cache.sliceRef !== activeSlice) return;

      const { lineTypes, filamentSlots, speeds } = cache.sliceRef.preview;
      const srcIdx = cache.extrusionSrcIdx;
      const colors = cache.extrusionColorAttr.array as Float32Array;
      const count = srcIdx.length;

      const filRgb = new Float32Array(Math.max(1, filaments.length) * 3);
      const tc = new THREE.Color();
      for (let i = 0; i < filaments.length; i++) {
        tc.set(filaments[i]?.color ?? "#3b82f6");
        filRgb[i * 3] = tc.r;
        filRgb[i * 3 + 1] = tc.g;
        filRgb[i * 3 + 2] = tc.b;
      }

      if (previewColorMode === "line_type") {
        for (let i = 0; i < count; i++) {
          const lt3 = lineTypes[srcIdx[i]] * 3;
          const r = LINE_TYPE_RGB[lt3] ?? 1;
          const g = LINE_TYPE_RGB[lt3 + 1] ?? 1;
          const b = LINE_TYPE_RGB[lt3 + 2] ?? 1;
          const c6 = i * 6;
          colors[c6] = r;
          colors[c6 + 1] = g;
          colors[c6 + 2] = b;
          colors[c6 + 3] = r;
          colors[c6 + 4] = g;
          colors[c6 + 5] = b;
        }
      } else if (previewColorMode === "filament") {
        const maxSlot = Math.max(0, filaments.length - 1);
        for (let i = 0; i < count; i++) {
          const s = Math.min(maxSlot, filamentSlots[srcIdx[i]]);
          const s3 = s * 3;
          const r = filRgb[s3];
          const g = filRgb[s3 + 1];
          const b = filRgb[s3 + 2];
          const c6 = i * 6;
          colors[c6] = r;
          colors[c6 + 1] = g;
          colors[c6 + 2] = b;
          colors[c6 + 3] = r;
          colors[c6 + 4] = g;
          colors[c6 + 5] = b;
        }
      } else {
        let minS = Infinity;
        let maxS = -Infinity;
        for (let i = 0; i < count; i++) {
          const s = speeds[srcIdx[i]];
          if (s < minS) minS = s;
          if (s > maxS) maxS = s;
        }
        const invSpan = maxS > minS ? 1 / (maxS - minS) : 0;
        for (let i = 0; i < count; i++) {
          const ratio = invSpan > 0 ? (speeds[srcIdx[i]] - minS) * invSpan : 0.5;
          const r = ratio < 0.5 ? 0 : (ratio - 0.5) * 2;
          const g = ratio < 0.5 ? ratio * 2 : (1 - ratio) * 2;
          const b = ratio < 0.5 ? 1 - ratio * 2 : 0;
          const c6 = i * 6;
          colors[c6] = r;
          colors[c6 + 1] = g;
          colors[c6 + 2] = b;
          colors[c6 + 3] = r;
          colors[c6 + 4] = g;
          colors[c6 + 5] = b;
        }
      }

      cache.extrusionColorAttr.needsUpdate = true;
      ctx.requestRender();
    }, [activeSlice, previewColorMode, filaments]);

    // O(1) travel layer visibility toggle
    useEffect(() => {
      const ctx = threeRef.current;
      if (!ctx?.previewCache) return;
      ctx.previewCache.travelLines.visible = showTravel;
      ctx.requestRender();
    }, [showTravel, activeSlice]);

    // Update drawRange for both layers when sliders move
    useEffect(() => {
      const ctx = threeRef.current;
      const cache = ctx?.previewCache;
      if (!ctx || !cache) return;
      const maxLayer = Math.max(1, cache.extrusionLayerOffsets.length - 1);
      const clampedLayer = Math.max(1, Math.min(maxLayer, previewLayer));
      const ratio = Math.max(0, Math.min(1, previewStepRatio));

      const extStart = cache.extrusionLayerOffsets[clampedLayer - 1];
      const extEnd = cache.extrusionLayerOffsets[clampedLayer];
      cache.extrusionLines.geometry.setDrawRange(0, Math.round(extStart + (extEnd - extStart) * ratio) * 2);

      const trvStart = cache.travelLayerOffsets[clampedLayer - 1];
      const trvEnd = cache.travelLayerOffsets[clampedLayer];
      cache.travelLines.geometry.setDrawRange(0, Math.round(trvStart + (trvEnd - trvStart) * ratio) * 2);

      ctx.requestRender();
    }, [previewLayer, previewStepRatio, activeSlice]);

    const handleDrop = (e: React.DragEvent<HTMLDivElement>) => {
      e.preventDefault();
      setDragOver(false);
      const files = Array.from(e.dataTransfer.files);
      if (files.length > 0) onDropFiles(files);
    };

    if (!webglSupported) {
      return (
        <div
          className={`relative flex-1 flex flex-col items-center justify-center text-secondary select-none ${isLightTheme ? "bg-[#eef2f6]" : "bg-[#16191f]"}`}
          onDragOver={(e) => {
            e.preventDefault();
            setDragOver(true);
          }}
          onDragLeave={() => setDragOver(false)}
          onDrop={handleDrop}
          data-testid="slicer-viewport-fallback"
        >
          <p className="text-13 font-medium text-primary">{t("viewport.webglUnavailable")}</p>
          <p className="text-12 text-tertiary mt-1">
            {printer.name} · {printer.bedWidth}×{printer.bedDepth}×{printer.bedHeight} mm · {objects.length}{" "}
            {t("objects.count")}
          </p>
        </div>
      );
    }

    return (
      <div
        ref={containerRef}
        className={`relative flex-1 min-w-0 min-h-0 overflow-hidden touch-none ${isLightTheme ? "bg-[#eef2f6]" : "bg-[#16191f]"}`}
        onDragOver={(e) => {
          e.preventDefault();
          setDragOver(true);
        }}
        onDragLeave={() => setDragOver(false)}
        onDrop={handleDrop}
      >
        {mode === "prepare" && transformMode === "lay_on_face" && (
          <div className="pointer-events-auto absolute top-3 left-1/2 -translate-x-1/2 z-10 inline-flex items-center gap-2 rounded-full border border-accent-primary/40 bg-surface-1/92 px-3 py-1 text-12 text-primary shadow-overlay-200 backdrop-blur-sm">
            <span>{t("viewport.layOnFaceHint")}</span>
            <button
              type="button"
              onClick={onExitLayOnFace}
              className="rounded px-1.5 py-0.5 text-11 text-secondary hover:bg-layer-transparent-hover hover:text-primary"
            >
              {t("viewport.cancel")}
            </button>
          </div>
        )}
        {dragOver && (
          <div className="pointer-events-none absolute inset-3 z-20 rounded-xl border-2 border-dashed border-accent-primary bg-accent-primary/10 flex items-center justify-center">
            <span className="rounded-md bg-surface-1 px-4 py-2 text-13 font-medium text-primary shadow-overlay-200">
              {t("viewport.dropHint")}
            </span>
          </div>
        )}
        {mode === "prepare" && objects.length === 0 && (
          <div className="pointer-events-none absolute inset-0 z-10 flex items-center justify-center">
            <div
              className={
                isLightTheme
                  ? "rounded-lg border border-subtle bg-surface-1/85 px-5 py-3 text-center shadow-overlay-100 backdrop-blur-sm"
                  : "rounded-lg border border-white/10 bg-black/45 px-5 py-3 text-center backdrop-blur-sm"
              }
            >
              <p className={`text-13 font-medium ${isLightTheme ? "text-primary" : "text-white/90"}`}>
                {t("viewport.emptyTitle")}
              </p>
              <p className={`text-11 mt-0.5 ${isLightTheme ? "text-secondary" : "text-white/60"}`}>
                {t("viewport.emptyHint")}
              </p>
            </div>
          </div>
        )}
      </div>
    );
  }
);
