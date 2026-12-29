import { forwardRef, useEffect, useImperativeHandle, useRef, useState } from "react";
import * as THREE from "three";
import { OrbitControls } from "three/examples/jsm/controls/OrbitControls.js";
import { TransformControls } from "three/examples/jsm/controls/TransformControls.js";
import { useTranslation } from "react-i18next";
import { computeLayOnFaceRotation } from "./engine/arrange";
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

export interface SlicerViewportRef {
  capturePlateThumbnail: () => Promise<Uint8Array | undefined>;
  resetCamera: (view: "iso" | "top" | "front" | "right") => void;
}

interface SlicerViewport3DProps {
  mode: "prepare" | "preview";
  transformMode: TransformMode;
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
  onDropFiles: (files: File[]) => void;
}

const BED_PLATE_COLORS: Record<BedPlateType, { base: number; grid: number }> = {
  textured_pei: { base: 0x3a3228, grid: 0x6b5c43 },
  smooth_pei: { base: 0x262930, grid: 0x454d5c },
  cool_plate: { base: 0x24303a, grid: 0x405a70 },
  engineering: { base: 0x2b2d30, grid: 0x52575e },
};

const TRAVEL_TYPE_ID = TOOLPATH_LINE_TYPES.indexOf("travel");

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
const ZERO_EMISSIVE = new THREE.Color(0x000000);
const OUT_OF_BOUNDS_COLOR = new THREE.Color(0xef4444);

function canCreateWebGL(): boolean {
  try {
    const canvas = document.createElement("canvas");
    return Boolean(canvas.getContext("webgl2") || canvas.getContext("webgl"));
  } catch {
    return false;
  }
}

interface CachedObjMesh {
  trianglesRef: Float32Array;
  overhangBaked: boolean;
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

function disposeGroup(group: THREE.Group): void {
  for (const child of [...group.children]) {
    const obj = child as THREE.Mesh | THREE.LineSegments;
    obj.geometry?.dispose();
    const mat = obj.material;
    if (Array.isArray(mat)) {
      for (const m of mat) m.dispose();
    } else if (mat) {
      mat.dispose();
    }
    group.remove(child);
  }
}

export const SlicerViewport3D = forwardRef<SlicerViewportRef, SlicerViewport3DProps>(
  function SlicerViewport3D(props, ref) {
    const { t } = useTranslation("slicer");
    const {
      mode,
      transformMode,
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
      onDropFiles,
    } = props;

    const containerRef = useRef<HTMLDivElement>(null);
    const [webglSupported] = useState<boolean>(() =>
      typeof document !== "undefined" ? canCreateWebGL() : false
    );
    const [dragOver, setDragOver] = useState(false);

    const threeRef = useRef<{
      renderer: THREE.WebGLRenderer;
      scene: THREE.Scene;
      camera: THREE.PerspectiveCamera;
      orbit: OrbitControls;
      gizmo: TransformControls;
      bedGroup: THREE.Group;
      modelGroup: THREE.Group;
      previewGroup: THREE.Group;
      objCache: Map<string, CachedObjMesh>;
      previewCache: CachedPreviewData | null;
      requestRender: () => void;
    } | null>(null);

    const callbacksRef = useRef({ onSelectObject, onTransformCommit, transformMode, mode, objects });
    callbacksRef.current = { onSelectObject, onTransformCommit, transformMode, mode, objects };

    useImperativeHandle(ref, () => ({
      capturePlateThumbnail: async () => {
        const ctx = threeRef.current;
        if (!ctx) return undefined;
        const { renderer, scene, camera, modelGroup, previewGroup, gizmo } = ctx;
        const prevModeVis = modelGroup.visible;
        const prevPrevVis = previewGroup.visible;
        const gizmoHelper = gizmo.getHelper();
        const prevGizmoVis = gizmoHelper.visible;
        modelGroup.visible = true;
        previewGroup.visible = false;
        gizmoHelper.visible = false;
        renderer.render(scene, camera);
        const dataUrl = renderer.domElement.toDataURL("image/png");
        modelGroup.visible = prevModeVis;
        previewGroup.visible = prevPrevVis;
        gizmoHelper.visible = prevGizmoVis;
        renderer.render(scene, camera);
        const b64 = dataUrl.split(",")[1];
        if (!b64) return undefined;
        const bin = atob(b64);
        const out = new Uint8Array(bin.length);
        for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
        return out;
      },
      resetCamera: (view) => {
        const ctx = threeRef.current;
        if (!ctx) return;
        const d = Math.max(printer.bedWidth, printer.bedDepth) * 1.45;
        if (view === "top") ctx.camera.position.set(0, 0.01, d);
        else if (view === "front") ctx.camera.position.set(0, -d, 60);
        else if (view === "right") ctx.camera.position.set(d, 0, 60);
        else ctx.camera.position.set(d * 0.72, -d * 0.85, d * 0.7);
        ctx.orbit.target.set(0, 0, 20);
        ctx.orbit.update();
        ctx.requestRender();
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
        renderer = new THREE.WebGLRenderer({ antialias: true, preserveDrawingBuffer: true });
      } catch {
        return;
      }
      renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, 2));
      renderer.setSize(width, height);
      renderer.setClearColor(0x16191f, 1);
      el.appendChild(renderer.domElement);

      const scene = new THREE.Scene();
      const camera = new THREE.PerspectiveCamera(42, width / height, 1, 5000);
      camera.up.set(0, 0, 1);
      camera.position.set(240, -280, 230);

      const orbit = new OrbitControls(camera, renderer.domElement);
      orbit.enableDamping = true;
      orbit.dampingFactor = 0.08;
      orbit.target.set(0, 0, 20);
      orbit.update();

      const prevCamPos = camera.position.clone();
      const prevCamQuat = camera.quaternion.clone();
      let rafId = 0;
      let disposed = false;

      const renderFrame = () => {
        rafId = 0;
        if (disposed) return;
        prevCamPos.copy(camera.position);
        prevCamQuat.copy(camera.quaternion);
        orbit.update();
        renderer.render(scene, camera);
        // Keep scheduling frames only while damping inertia is still moving the camera.
        const posDelta = prevCamPos.distanceToSquared(camera.position);
        const quatDelta = 1 - Math.abs(prevCamQuat.dot(camera.quaternion));
        if (posDelta > 1e-6 || quatDelta > 1e-7) {
          rafId = requestAnimationFrame(renderFrame);
        }
      };

      const requestRender = () => {
        if (!disposed && rafId === 0) {
          rafId = requestAnimationFrame(renderFrame);
        }
      };

      orbit.addEventListener("change", requestRender);

      const gizmo = new TransformControls(camera, renderer.domElement);
      gizmo.addEventListener("change", requestRender);
      gizmo.addEventListener("dragging-changed", (ev) => {
        orbit.enabled = !ev.value;
        requestRender();
      });
      gizmo.addEventListener("mouseUp", () => {
        const attached = gizmo.object as THREE.Mesh | undefined;
        const objId = attached?.userData?.objId as string | undefined;
        if (!attached || !objId) return;
        const posZ = Math.max(0, attached.position.z);
        attached.position.z = posZ;
        callbacksRef.current.onTransformCommit(objId, {
          position: [
            Number(attached.position.x.toFixed(2)),
            Number(attached.position.y.toFixed(2)),
            Number(posZ.toFixed(2)),
          ],
          rotation: [
            Number(attached.rotation.x.toFixed(4)),
            Number(attached.rotation.y.toFixed(4)),
            Number(attached.rotation.z.toFixed(4)),
          ],
          scale: [
            Number(Math.max(0.05, Math.abs(attached.scale.x)).toFixed(3)),
            Number(Math.max(0.05, Math.abs(attached.scale.y)).toFixed(3)),
            Number(Math.max(0.05, Math.abs(attached.scale.z)).toFixed(3)),
          ],
        });
      });

      const hemi = new THREE.HemisphereLight(0xf8fafc, 0x334155, 1.0);
      hemi.position.set(0, 0, 500);
      scene.add(hemi);
      const dir1 = new THREE.DirectionalLight(0xffffff, 0.9);
      dir1.position.set(220, -240, 380);
      scene.add(dir1);
      const dir2 = new THREE.DirectionalLight(0x94a3b8, 0.45);
      dir2.position.set(-220, 260, 180);
      scene.add(dir2);

      const bedGroup = new THREE.Group();
      const modelGroup = new THREE.Group();
      const previewGroup = new THREE.Group();
      scene.add(bedGroup, modelGroup, previewGroup, gizmo.getHelper());

      const raycaster = new THREE.Raycaster();
      const pointer = new THREE.Vector2();
      let downPos = { x: 0, y: 0 };

      const onPointerDown = (ev: PointerEvent) => {
        downPos = { x: ev.clientX, y: ev.clientY };
      };
      const onPointerUp = (ev: PointerEvent) => {
        if (callbacksRef.current.mode !== "prepare") return;
        if (Math.hypot(ev.clientX - downPos.x, ev.clientY - downPos.y) > 5) return;
        const rect = renderer.domElement.getBoundingClientRect();
        pointer.x = ((ev.clientX - rect.left) / rect.width) * 2 - 1;
        pointer.y = -((ev.clientY - rect.top) / rect.height) * 2 + 1;
        raycaster.setFromCamera(pointer, camera);
        const hits = raycaster.intersectObjects(modelGroup.children, false);
        if (hits.length === 0) {
          callbacksRef.current.onSelectObject(null);
          return;
        }
        const hit = hits[0];
        const objId = hit.object.userData?.objId as string | undefined;
        if (!objId) return;
        callbacksRef.current.onSelectObject(objId);

        if (callbacksRef.current.transformMode === "lay_on_face" && hit.face) {
          const n = hit.face.normal.clone().transformDirection(hit.object.matrixWorld);
          const rot = computeLayOnFaceRotation([n.x, n.y, n.z]);
          callbacksRef.current.onTransformCommit(objId, {
            rotation: rot,
            position: [hit.object.position.x, hit.object.position.y, 0],
          });
        }
      };

      renderer.domElement.addEventListener("pointerdown", onPointerDown);
      renderer.domElement.addEventListener("pointerup", onPointerUp);

      const objCache = new Map<string, CachedObjMesh>();
      threeRef.current = {
        renderer,
        scene,
        camera,
        orbit,
        gizmo,
        bedGroup,
        modelGroup,
        previewGroup,
        objCache,
        previewCache: null,
        requestRender,
      };

      const resizeObs = new ResizeObserver(() => {
        if (!containerRef.current) return;
        const w = Math.max(100, containerRef.current.clientWidth);
        const h = Math.max(100, containerRef.current.clientHeight);
        camera.aspect = w / h;
        camera.updateProjectionMatrix();
        renderer.setSize(w, h);
        requestRender();
      });
      resizeObs.observe(el);

      requestRender();

      return () => {
        disposed = true;
        if (rafId !== 0) cancelAnimationFrame(rafId);
        resizeObs.disconnect();
        orbit.removeEventListener("change", requestRender);
        renderer.domElement.removeEventListener("pointerdown", onPointerDown);
        renderer.domElement.removeEventListener("pointerup", onPointerUp);
        for (const cached of objCache.values()) {
          cached.geometry.dispose();
          cached.material.dispose();
        }
        objCache.clear();
        disposeGroup(bedGroup);
        disposeGroup(previewGroup);
        gizmo.dispose();
        orbit.dispose();
        renderer.dispose();
        if (renderer.domElement.parentNode === el) {
          el.removeChild(renderer.domElement);
        }
        threeRef.current = null;
      };
    }, [webglSupported]);

    // Rebuild build plate only when printer dimensions or plate surface changes
    useEffect(() => {
      const ctx = threeRef.current;
      if (!ctx) return;
      disposeGroup(ctx.bedGroup);
      const colors = BED_PLATE_COLORS[bedPlateType];
      const w = printer.bedWidth;
      const d = printer.bedDepth;
      const h = printer.bedHeight;

      const bedGeo = new THREE.PlaneGeometry(w, d);
      const bedMat = new THREE.MeshStandardMaterial({
        color: colors.base,
        roughness: bedPlateType === "textured_pei" ? 0.85 : 0.45,
        metalness: 0.15,
      });
      const bedMesh = new THREE.Mesh(bedGeo, bedMat);
      bedMesh.position.z = -0.15;
      ctx.bedGroup.add(bedMesh);

      const maxDim = Math.max(w, d);
      const grid = new THREE.GridHelper(maxDim, Math.max(8, Math.round(maxDim / 20)), colors.grid, 0x333945);
      grid.rotation.x = Math.PI / 2;
      grid.scale.set(w / maxDim, 1, d / maxDim);
      grid.position.z = 0.02;
      ctx.bedGroup.add(grid);

      const boxGeo = new THREE.EdgesGeometry(new THREE.BoxGeometry(w, d, h));
      const boxLine = new THREE.LineSegments(
        boxGeo,
        new THREE.LineBasicMaterial({ color: 0x3f4756, transparent: true, opacity: 0.4 })
      );
      boxLine.position.z = h / 2;
      ctx.bedGroup.add(boxLine);

      const axes = new THREE.AxesHelper(Math.min(w, d) * 0.16);
      axes.position.set(-w / 2, -d / 2, 0.5);
      ctx.bedGroup.add(axes);

      ctx.requestRender();
    }, [printer.bedWidth, printer.bedDepth, printer.bedHeight, bedPlateType]);

    // Sync scene objects with PERSISTENT BufferGeometry cache (zero GPU re-upload on select/move/recolor!)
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
          const geo = new THREE.BufferGeometry();
          geo.setAttribute("position", new THREE.BufferAttribute(obj.triangles, 3));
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
          });
          const mesh = new THREE.Mesh(geo, mat);
          mesh.userData = { objId: obj.id };
          ctx.modelGroup.add(mesh);
          entry = {
            trianglesRef: obj.triangles,
            overhangBaked: showOverhangs,
            geometry: geo,
            material: mat,
            mesh,
          };
          ctx.objCache.set(obj.id, entry);
        } else {
          entry = existing;
        }

        const isOutOfBounds =
          Math.abs(obj.position[0]) + (obj.bbox.size[0] * obj.scale[0]) / 2 > hw ||
          Math.abs(obj.position[1]) + (obj.bbox.size[1] * obj.scale[1]) / 2 > hd;

        entry.mesh.visible = obj.visible;
        entry.mesh.position.set(obj.position[0], obj.position[1], obj.position[2]);
        entry.mesh.rotation.set(obj.rotation[0], obj.rotation[1], obj.rotation[2]);
        entry.mesh.scale.set(
          obj.scale[0] * (obj.mirror[0] ? -1 : 1),
          obj.scale[1] * (obj.mirror[1] ? -1 : 1),
          obj.scale[2] * (obj.mirror[2] ? -1 : 1)
        );
        if (!showOverhangs) {
          entry.material.color.copy(isOutOfBounds ? OUT_OF_BOUNDS_COLOR : tempColor);
        }
        const selected = obj.id === selectedObjectId;
        entry.material.emissive.copy(selected ? SELECTED_EMISSIVE : ZERO_EMISSIVE);
        entry.material.emissiveIntensity = selected ? 0.25 : 0;
      }

      // Evict removed objects
      for (const [id, cached] of ctx.objCache) {
        if (!activeIds.has(id)) {
          if (ctx.gizmo.object === cached.mesh) ctx.gizmo.detach();
          ctx.modelGroup.remove(cached.mesh);
          cached.geometry.dispose();
          cached.material.dispose();
          ctx.objCache.delete(id);
        }
      }

      ctx.requestRender();
    }, [objects, filaments, selectedObjectId, showOverhangs, printer.bedWidth, printer.bedDepth]);

    // Attach / toggle TransformControls gizmo
    useEffect(() => {
      const ctx = threeRef.current;
      if (!ctx) return;
      ctx.modelGroup.visible = mode === "prepare";
      ctx.previewGroup.visible = mode === "preview";

      if (mode === "prepare" && selectedObjectId && transformMode !== "lay_on_face") {
        const cached = ctx.objCache.get(selectedObjectId);
        if (cached && cached.mesh.visible) {
          ctx.gizmo.setMode(transformMode);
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

      // Precompute filament RGB palette once outside the loop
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
          const t = invSpan > 0 ? (speeds[srcIdx[i]] - minS) * invSpan : 0.5;
          const r = t < 0.5 ? 0 : (t - 0.5) * 2;
          const g = t < 0.5 ? t * 2 : (1 - t) * 2;
          const b = t < 0.5 ? 1 - t * 2 : 0;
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

    // O(1) travel layer visibility toggle (0.01 ms!)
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
          className="relative flex-1 flex flex-col items-center justify-center bg-[#16191f] text-secondary select-none"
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
        className="relative flex-1 min-w-0 min-h-0 overflow-hidden bg-[#16191f]"
        onDragOver={(e) => {
          e.preventDefault();
          setDragOver(true);
        }}
        onDragLeave={() => setDragOver(false)}
        onDrop={handleDrop}
      >
        {dragOver && (
          <div className="pointer-events-none absolute inset-3 z-20 rounded-xl border-2 border-dashed border-accent-primary bg-accent-primary/10 flex items-center justify-center">
            <span className="rounded-md bg-surface-1 px-4 py-2 text-13 font-medium text-primary shadow-overlay-200">
              {t("viewport.dropHint")}
            </span>
          </div>
        )}
        {mode === "prepare" && objects.length === 0 && (
          <div className="pointer-events-none absolute inset-0 z-10 flex items-center justify-center">
            <div className="rounded-lg border border-white/10 bg-black/45 px-5 py-3 text-center backdrop-blur-sm">
              <p className="text-13 text-white/90 font-medium">{t("viewport.emptyTitle")}</p>
              <p className="text-11 text-white/60 mt-0.5">{t("viewport.emptyHint")}</p>
            </div>
          </div>
        )}
      </div>
    );
  }
);
