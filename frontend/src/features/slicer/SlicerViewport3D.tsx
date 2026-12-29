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

function speedToRgb(speed: number, minS: number, maxS: number): [number, number, number] {
  const t = maxS > minS ? Math.max(0, Math.min(1, (speed - minS) / (maxS - minS))) : 0.5;
  // Blue -> Cyan -> Green -> Yellow -> Red
  const r = Math.min(1, Math.max(0, t < 0.5 ? 0 : (t - 0.5) * 2));
  const g = Math.min(1, Math.max(0, t < 0.5 ? t * 2 : (1 - t) * 2));
  const b = Math.min(1, Math.max(0, t < 0.5 ? 1 - t * 2 : 0));
  return [r, g, b];
}

function canCreateWebGL(): boolean {
  try {
    const canvas = document.createElement("canvas");
    return Boolean(canvas.getContext("webgl2") || canvas.getContext("webgl"));
  } catch {
    return false;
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
    const [webglSupported] = useState<boolean>(() => (typeof document !== "undefined" ? canCreateWebGL() : false));
    const [dragOver, setDragOver] = useState(false);

    // Refs to keep Three.js callbacks fresh without remounting WebGL
    const threeRef = useRef<{
      renderer: THREE.WebGLRenderer;
      scene: THREE.Scene;
      camera: THREE.PerspectiveCamera;
      orbit: OrbitControls;
      gizmo: TransformControls;
      bedGroup: THREE.Group;
      modelGroup: THREE.Group;
      previewGroup: THREE.Group;
      meshesByObjId: Map<string, THREE.Mesh>;
      previewLines?: THREE.LineSegments;
      layerOffsets?: Uint32Array;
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
      },
    }));

    // Mount Three.js scene once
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
      // Z-up CAD/3D-printing coordinate convention
      const camera = new THREE.PerspectiveCamera(42, width / height, 1, 5000);
      camera.up.set(0, 0, 1);
      camera.position.set(240, -280, 230);

      const orbit = new OrbitControls(camera, renderer.domElement);
      orbit.enableDamping = true;
      orbit.dampingFactor = 0.08;
      orbit.target.set(0, 0, 20);
      orbit.update();

      const gizmo = new TransformControls(camera, renderer.domElement);
      gizmo.addEventListener("dragging-changed", (ev) => {
        orbit.enabled = !ev.value;
      });
      gizmo.addEventListener("mouseUp", () => {
        const attached = gizmo.object as THREE.Mesh | undefined;
        const objId = attached?.userData?.objId as string | undefined;
        if (!attached || !objId) return;
        // Seat Z cleanly at >= 0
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
          callbacksRef.current.onTransformCommit(objId, { rotation: rot, position: [hit.object.position.x, hit.object.position.y, 0] });
        }
      };

      renderer.domElement.addEventListener("pointerdown", onPointerDown);
      renderer.domElement.addEventListener("pointerup", onPointerUp);

      threeRef.current = {
        renderer,
        scene,
        camera,
        orbit,
        gizmo,
        bedGroup,
        modelGroup,
        previewGroup,
        meshesByObjId: new Map(),
      };

      const resizeObs = new ResizeObserver(() => {
        if (!containerRef.current) return;
        const w = Math.max(100, containerRef.current.clientWidth);
        const h = Math.max(100, containerRef.current.clientHeight);
        camera.aspect = w / h;
        camera.updateProjectionMatrix();
        renderer.setSize(w, h);
      });
      resizeObs.observe(el);

      let raf = 0;
      const animate = () => {
        raf = requestAnimationFrame(animate);
        orbit.update();
        renderer.render(scene, camera);
      };
      animate();

      return () => {
        cancelAnimationFrame(raf);
        resizeObs.disconnect();
        renderer.domElement.removeEventListener("pointerdown", onPointerDown);
        renderer.domElement.removeEventListener("pointerup", onPointerUp);
        gizmo.dispose();
        orbit.dispose();
        renderer.dispose();
        if (renderer.domElement.parentNode === el) {
          el.removeChild(renderer.domElement);
        }
        threeRef.current = null;
      };
    }, [webglSupported]);

    // Rebuild build plate when printer or plate type changes
    useEffect(() => {
      const ctx = threeRef.current;
      if (!ctx) return;
      ctx.bedGroup.clear();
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

      const grid = new THREE.GridHelper(Math.max(w, d), Math.max(8, Math.round(Math.max(w, d) / 20)), colors.grid, 0x333945);
      grid.rotation.x = Math.PI / 2;
      grid.scale.set(w / Math.max(w, d), 1, d / Math.max(w, d));
      grid.position.z = 0.02;
      ctx.bedGroup.add(grid);

      // Printable volume wireframe
      const boxGeo = new THREE.EdgesGeometry(new THREE.BoxGeometry(w, d, h));
      const boxLine = new THREE.LineSegments(
        boxGeo,
        new THREE.LineBasicMaterial({ color: 0x3f4756, transparent: true, opacity: 0.4 })
      );
      boxLine.position.z = h / 2;
      ctx.bedGroup.add(boxLine);

      // Origin axes
      const axes = new THREE.AxesHelper(Math.min(w, d) * 0.16);
      axes.position.set(-w / 2, -d / 2, 0.5);
      ctx.bedGroup.add(axes);
    }, [printer.bedWidth, printer.bedDepth, printer.bedHeight, bedPlateType]);

    // Sync scene objects onto 3D model group
    useEffect(() => {
      const ctx = threeRef.current;
      if (!ctx) return;
      ctx.gizmo.detach();
      for (const child of [...ctx.modelGroup.children]) {
        const mesh = child as THREE.Mesh;
        mesh.geometry?.dispose();
        (mesh.material as THREE.Material)?.dispose();
        ctx.modelGroup.remove(child);
      }
      ctx.meshesByObjId.clear();

      const hw = printer.bedWidth * 0.5;
      const hd = printer.bedDepth * 0.5;

      for (const obj of objects) {
        if (!obj.visible) continue;
        const geo = new THREE.BufferGeometry();
        geo.setAttribute("position", new THREE.BufferAttribute(obj.triangles, 3));
        geo.setAttribute("normal", new THREE.BufferAttribute(obj.normals, 3));

        const slot = filaments[obj.filamentSlot] ?? filaments[0];
        const baseColor = new THREE.Color(slot?.color ?? "#3b82f6");
        const isOutOfBounds =
          Math.abs(obj.position[0]) + (obj.bbox.size[0] * obj.scale[0]) / 2 > hw ||
          Math.abs(obj.position[1]) + (obj.bbox.size[1] * obj.scale[1]) / 2 > hd;

        let mat: THREE.Material;
        if (showOverhangs) {
          const colors = new Float32Array(obj.normals.length);
          for (let i = 0; i < obj.normals.length; i += 3) {
            const nz = obj.normals[i + 2];
            if (nz < -0.5) {
              colors[i] = 0.96;
              colors[i + 1] = 0.25;
              colors[i + 2] = 0.25;
            } else {
              colors[i] = baseColor.r;
              colors[i + 1] = baseColor.g;
              colors[i + 2] = baseColor.b;
            }
          }
          geo.setAttribute("color", new THREE.BufferAttribute(colors, 3));
          mat = new THREE.MeshStandardMaterial({ vertexColors: true, roughness: 0.45, metalness: 0.08 });
        } else {
          mat = new THREE.MeshStandardMaterial({
            color: isOutOfBounds ? 0xef4444 : baseColor,
            roughness: 0.42,
            metalness: 0.1,
            emissive: obj.id === selectedObjectId ? new THREE.Color(0x1d4ed8) : new THREE.Color(0x000000),
            emissiveIntensity: obj.id === selectedObjectId ? 0.25 : 0,
          });
        }

        const mesh = new THREE.Mesh(geo, mat);
        mesh.position.set(obj.position[0], obj.position[1], obj.position[2]);
        mesh.rotation.set(obj.rotation[0], obj.rotation[1], obj.rotation[2]);
        mesh.scale.set(
          obj.scale[0] * (obj.mirror[0] ? -1 : 1),
          obj.scale[1] * (obj.mirror[1] ? -1 : 1),
          obj.scale[2] * (obj.mirror[2] ? -1 : 1)
        );
        mesh.userData = { objId: obj.id };
        ctx.modelGroup.add(mesh);
        ctx.meshesByObjId.set(obj.id, mesh);
      }
    }, [objects, filaments, selectedObjectId, showOverhangs, printer.bedWidth, printer.bedDepth]);

    // Attach / toggle TransformControls gizmo
    useEffect(() => {
      const ctx = threeRef.current;
      if (!ctx) return;
      ctx.modelGroup.visible = mode === "prepare";
      ctx.previewGroup.visible = mode === "preview";

      if (mode === "prepare" && selectedObjectId && transformMode !== "lay_on_face") {
        const mesh = ctx.meshesByObjId.get(selectedObjectId);
        if (mesh) {
          ctx.gizmo.setMode(transformMode);
          ctx.gizmo.attach(mesh);
          ctx.gizmo.getHelper().visible = true;
          return;
        }
      }
      ctx.gizmo.detach();
      ctx.gizmo.getHelper().visible = false;
    }, [mode, selectedObjectId, transformMode, objects]);

    // Rebuild G-code preview toolpath line buffer
    useEffect(() => {
      const ctx = threeRef.current;
      if (!ctx) return;
      for (const child of [...ctx.previewGroup.children]) {
        const ls = child as THREE.LineSegments;
        ls.geometry?.dispose();
        (ls.material as THREE.Material)?.dispose();
        ctx.previewGroup.remove(child);
      }
      ctx.previewLines = undefined;
      ctx.layerOffsets = undefined;

      if (!activeSlice) return;
      const { positions, lineTypes, filamentSlots, speeds, layerOffsets } = activeSlice.preview;
      const segCount = lineTypes.length;
      if (segCount === 0) return;

      const hw = activeSlice.bedWidth * 0.5;
      const hd = activeSlice.bedDepth * 0.5;
      const worldPos = new Float32Array(positions.length);
      const colors = new Float32Array(segCount * 6);

      const lineTypePalette = TOOLPATH_LINE_TYPES.map((lt) => new THREE.Color(LINE_TYPE_COLORS[lt]));
      const travelId = TOOLPATH_LINE_TYPES.indexOf("travel");
      let minSpd = Infinity;
      let maxSpd = -Infinity;
      if (previewColorMode === "speed") {
        for (let i = 0; i < segCount; i++) {
          if (lineTypes[i] === travelId) continue;
          if (speeds[i] < minSpd) minSpd = speeds[i];
          if (speeds[i] > maxSpd) maxSpd = speeds[i];
        }
      }

      for (let i = 0; i < segCount; i++) {
        const p6 = i * 6;
        const isTravel = lineTypes[i] === travelId;
        if (isTravel && !showTravel) {
          // Collapse hidden travel segment to origin (fast drawRange-friendly toggle)
          worldPos[p6] = worldPos[p6 + 1] = worldPos[p6 + 2] = 0;
          worldPos[p6 + 3] = worldPos[p6 + 4] = worldPos[p6 + 5] = 0;
          continue;
        }
        worldPos[p6] = positions[p6] - hw;
        worldPos[p6 + 1] = positions[p6 + 1] - hd;
        worldPos[p6 + 2] = positions[p6 + 2];
        worldPos[p6 + 3] = positions[p6 + 3] - hw;
        worldPos[p6 + 4] = positions[p6 + 4] - hd;
        worldPos[p6 + 5] = positions[p6 + 5];

        let r = 1;
        let g = 1;
        let b = 1;
        if (isTravel) {
          r = 0.37;
          g = 0.65;
          b = 0.98;
        } else if (previewColorMode === "filament") {
          const fc = new THREE.Color(filaments[filamentSlots[i]]?.color ?? "#3b82f6");
          r = fc.r;
          g = fc.g;
          b = fc.b;
        } else if (previewColorMode === "speed") {
          [r, g, b] = speedToRgb(speeds[i], minSpd, maxSpd);
        } else {
          const c = lineTypePalette[lineTypes[i]] ?? lineTypePalette[0];
          r = c.r;
          g = c.g;
          b = c.b;
        }
        colors[p6] = r;
        colors[p6 + 1] = g;
        colors[p6 + 2] = b;
        colors[p6 + 3] = r;
        colors[p6 + 4] = g;
        colors[p6 + 5] = b;
      }

      const geo = new THREE.BufferGeometry();
      geo.setAttribute("position", new THREE.BufferAttribute(worldPos, 3));
      geo.setAttribute("color", new THREE.BufferAttribute(colors, 3));
      const mat = new THREE.LineBasicMaterial({ vertexColors: true });
      const lines = new THREE.LineSegments(geo, mat);
      ctx.previewGroup.add(lines);
      ctx.previewLines = lines;
      ctx.layerOffsets = layerOffsets;
    }, [activeSlice, previewColorMode, showTravel, filaments]);

    // Update visible drawRange when layer / step sliders move
    useEffect(() => {
      const ctx = threeRef.current;
      if (!ctx?.previewLines || !ctx.layerOffsets) return;
      const maxLayer = Math.max(1, ctx.layerOffsets.length - 1);
      const clampedLayer = Math.max(1, Math.min(maxLayer, previewLayer));
      const layerStart = ctx.layerOffsets[clampedLayer - 1];
      const layerEnd = ctx.layerOffsets[clampedLayer];
      const ratio = Math.max(0, Math.min(1, previewStepRatio));
      const endSeg = Math.round(layerStart + (layerEnd - layerStart) * ratio);
      ctx.previewLines.geometry.setDrawRange(0, endSeg * 2);
    }, [previewLayer, previewStepRatio, activeSlice, previewColorMode, showTravel]);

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
