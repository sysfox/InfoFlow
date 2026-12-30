import { zipSync, strToU8 } from "fflate";
import { md5Bytes } from "./md5";
import {
  LINE_TYPE_TO_ID,
  type BedPlateType,
  type FilamentProfile,
  type PlateSliceOutput,
  type PrinterProfile,
  type ProcessProfile,
} from "./types";

// Minimal valid 1x1 transparent PNG fallback when headless/WebGL thumbnail capture is unavailable.
const FALLBACK_PNG = new Uint8Array([
  0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d,
  0x49, 0x48, 0x44, 0x52, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
  0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4, 0x89, 0x00, 0x00, 0x00,
  0x0d, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
  0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00, 0x00, 0x00, 0x00, 0x49,
  0x45, 0x4e, 0x44, 0xae, 0x42, 0x60, 0x82,
]);

export interface Package3mfOptions {
  bedPlateType?: BedPlateType;
  smallThumbnails?: Map<number, Uint8Array>;
  noLightThumbnails?: Map<number, Uint8Array>;
}

function xmlEscape(s: string): string {
  return s
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;");
}

export function bedPlateTypeTo3mfBedType(bedPlateType?: BedPlateType): string {
  switch (bedPlateType) {
    case "smooth_pei":
      return "hot_plate";
    case "cool_plate":
      return "cool_plate";
    case "engineering":
      return "eng_plate";
    case "textured_pei":
    default:
      return "textured_plate";
  }
}

interface PlateFeatureFlags {
  hasSupport: boolean;
  hasWipeTower: boolean;
  supportSlots: Set<number>;
}

function analyzePlateFeatures(
  plate: PlateSliceOutput,
  process: ProcessProfile
): PlateFeatureFlags {
  const supportId = LINE_TYPE_TO_ID.support;
  const supportIfaceId = LINE_TYPE_TO_ID.support_interface;
  const wipeTowerId = LINE_TYPE_TO_ID.wipe_tower;
  const supportSlots = new Set<number>();
  let hasSupport = false;
  let hasWipeTower = false;

  const lineTypes = plate.preview?.lineTypes;
  const slots = plate.preview?.filamentSlots;
  if (lineTypes && lineTypes.length > 0) {
    for (let i = 0; i < lineTypes.length; i++) {
      const lt = lineTypes[i];
      if (lt === supportId || lt === supportIfaceId) {
        hasSupport = true;
        if (slots && i < slots.length) supportSlots.add(slots[i]);
      } else if (lt === wipeTowerId) {
        hasWipeTower = true;
      }
    }
  }

  if (!hasSupport && process.support.enabled) {
    hasSupport = true;
  }
  if (
    !hasWipeTower &&
    process.others.wipeTowerEnabled &&
    plate.stats.perFilament.length > 1
  ) {
    hasWipeTower = true;
  }

  return { hasSupport, hasWipeTower, supportSlots };
}

function computeBboxAll(plate: PlateSliceOutput, printer: PrinterProfile): [number, number, number, number] {
  let minX = Infinity;
  let minY = Infinity;
  let maxX = -Infinity;
  let maxY = -Infinity;
  for (const o of plate.objectsMeta) {
    if (o.bbox.length >= 4) {
      minX = Math.min(minX, o.bbox[0]);
      minY = Math.min(minY, o.bbox[1]);
      maxX = Math.max(maxX, o.bbox[2]);
      maxY = Math.max(maxY, o.bbox[3]);
    }
  }
  return Number.isFinite(minX)
    ? [minX, minY, maxX, maxY]
    : [0, 0, printer.bedWidth, printer.bedDepth];
}

function buildProjectSettings(
  printer: PrinterProfile,
  filaments: FilamentProfile[],
  process: ProcessProfile,
  bedType: string
): Record<string, unknown> {
  return {
    generator: "InfoFlow Web Slicer",
    printer_model: printer.modelCode,
    printer_settings_id: printer.name,
    gcode_flavor: printer.gcodeFlavor ?? "marlin",
    nozzle_diameter: [printer.nozzleDiameter],
    bed_type: bedType,
    machine_max_speed_x: printer.maxSpeedXYMmS ? [printer.maxSpeedXYMmS] : undefined,
    machine_max_acceleration_travel: printer.maxTravelAccelMmS2
      ? [printer.maxTravelAccelMmS2]
      : undefined,
    use_relative_e_distances:
      (process.useRelativeE ?? printer.gcodeFlavor === "klipper") ? "1" : "0",
    exclude_object:
      (process.excludeObject ?? printer.supportsExcludeObject ?? false) ? "1" : "0",
    layer_height: process.quality.layerHeight,
    initial_layer_print_height: process.quality.firstLayerHeight,
    line_width: process.quality.lineWidth,
    outer_wall_line_width: process.quality.outerWallLineWidth,
    inner_wall_line_width: process.innerWallLineWidth ?? process.quality.lineWidth,
    initial_layer_line_width: process.initialLayerLineWidth ?? process.quality.lineWidth,
    sparse_infill_line_width: process.sparseInfillLineWidth ?? process.quality.lineWidth,
    top_surface_line_width: process.topSurfaceLineWidth ?? process.quality.lineWidth,
    internal_solid_infill_line_width:
      process.internalSolidInfillLineWidth ?? process.quality.lineWidth,
    support_line_width: process.supportLineWidth ?? process.quality.lineWidth,
    seam_position: process.quality.seamPosition,
    wall_loops: process.strength.wallLoops,
    top_shell_layers: process.strength.topShellLayers,
    bottom_shell_layers: process.strength.bottomShellLayers,
    sparse_infill_density: `${process.strength.infillDensityPct}%`,
    sparse_infill_pattern: process.strength.infillPattern,
    wall_sequence: process.strength.wallOrder === "outer_first" ? "outer wall/inner wall" : "inner wall/outer wall",
    outer_wall_speed: process.speed.outerWallMmS,
    inner_wall_speed: process.speed.innerWallMmS,
    sparse_infill_speed: process.speed.infillMmS,
    top_surface_speed: process.speed.topBottomMmS,
    support_speed: process.speed.supportMmS,
    initial_layer_speed: process.speed.firstLayerMmS,
    initial_layer_infill_speed: process.initialLayerInfillSpeedMmS ?? process.speed.firstLayerMmS,
    travel_speed: process.speed.travelMmS,
    bridge_speed: process.bridgeSpeedMmS,
    bridge_flow: process.bridgeFlowRatio,
    default_acceleration: process.speed.defaultAccelMmS2,
    outer_wall_acceleration: process.outerWallAccelMmS2,
    top_surface_acceleration: process.topSurfaceAccelMmS2,
    initial_layer_acceleration: process.initialLayerAccelMmS2,
    travel_acceleration: process.travelAccelMmS2,
    enable_overhang_speed: process.enableOverhangSpeed ? "1" : "0",
    overhang_speeds: process.overhangSpeedsMmS,
    elefant_foot_compensation: process.elephantFootCompMm,
    wipe: process.wipeOnRetract ? "1" : "0",
    wipe_distance: process.wipeDistanceMm,
    z_hop: process.others.zHopMm,
    enable_arc_fitting: process.enableArcFitting ? "1" : "0",
    resolution: process.arcResolutionMm,
    enable_support: process.support.enabled ? "1" : "0",
    support_type: process.support.type,
    support_threshold_angle: process.support.overhangAngleDeg,
    support_top_z_distance: process.support.zGapMm,
    support_object_xy_distance: process.support.xyGapMm,
    support_interface_top_layers: process.support.interfaceLayers,
    brim_type: process.others.adhesion,
    brim_width: process.others.brimWidthMm,
    skirt_loops: process.others.skirtLoops,
    skirt_distance: process.others.skirtDistanceMm,
    raft_layers: process.others.raftLayers,
    enable_prime_tower: process.others.wipeTowerEnabled ? "1" : "0",
    prime_tower_width: process.others.wipeTowerWidthMm,
    filament_type: filaments.map((f) => f.material),
    filament_colour: filaments.map((f) => f.color),
    filament_flow_ratio: filaments.map((f) => f.flowRatio),
    filament_max_volumetric_speed: filaments.map((f) => f.maxVolumetricSpeedMm3S ?? null),
    nozzle_temperature: filaments.map((f) => f.nozzleTemp),
    nozzle_temperature_initial_layer: filaments.map((f) => f.nozzleTempFirstLayer),
    cool_plate_temp: filaments.map((f) => (bedType === "cool_plate" ? f.bedTemp : 0)),
    cool_plate_temp_initial_layer: filaments.map((f) =>
      bedType === "cool_plate" ? f.bedTempFirstLayer : 0
    ),
    hot_plate_temp: filaments.map((f) => (bedType === "hot_plate" ? f.bedTemp : 0)),
    hot_plate_temp_initial_layer: filaments.map((f) =>
      bedType === "hot_plate" ? f.bedTempFirstLayer : 0
    ),
    eng_plate_temp: filaments.map((f) => (bedType === "eng_plate" ? f.bedTemp : 0)),
    eng_plate_temp_initial_layer: filaments.map((f) =>
      bedType === "eng_plate" ? f.bedTempFirstLayer : 0
    ),
    textured_plate_temp: filaments.map((f) => (bedType === "textured_plate" ? f.bedTemp : 0)),
    textured_plate_temp_initial_layer: filaments.map((f) =>
      bedType === "textured_plate" ? f.bedTempFirstLayer : 0
    ),
    fan_min_speed: filaments.map((f) => f.fanMinPct),
    fan_max_speed: filaments.map((f) => f.fanMaxPct),
    close_fan_the_first_x_layers: filaments.map((f) => f.closeFanFirstLayers ?? 1),
    overhang_fan_speed: filaments.map((f) => f.overhangFanSpeedPct ?? null),
    overhang_fan_threshold: filaments.map((f) => f.overhangFanThresholdPct ?? null),
    slow_down_layer_time: filaments.map((f) => f.minLayerTimeS ?? null),
    slow_down_min_speed: filaments.map((f) => f.slowDownMinSpeedMmS ?? null),
    pressure_advance: filaments.map((f) => f.pressureAdvance ?? null),
  };
}

function package3mfInternal(
  plates: PlateSliceOutput[],
  printer: PrinterProfile,
  filaments: FilamentProfile[],
  process: ProcessProfile,
  variant: "bambu" | "flashforge",
  thumbnails?: Map<number, Uint8Array>,
  options?: Package3mfOptions
): Uint8Array {
  const files: Record<string, Uint8Array | [Uint8Array, { level: 0 }]> = {};

  files["[Content_Types].xml"] = strToU8(
    `<?xml version="1.0" encoding="UTF-8"?>` +
      `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
      `<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
      `<Default Extension="model" ContentType="application/vnd.ms-package.3dmanufacturing-3dmodel+xml"/>` +
      `<Default Extension="png" ContentType="image/png"/>` +
      `<Default Extension="gcode" ContentType="text/x.gcode"/>` +
      `</Types>`
  );

  const relsEntries = [
    `<Relationship Target="/3D/3dmodel.model" Id="rel-1" Type="http://schemas.microsoft.com/3dmanufacturing/2013/01/3dmodel"/>`,
    `<Relationship Target="/Metadata/plate_1.png" Id="rel-2" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/thumbnail"/>`,
  ];
  if (variant === "bambu") {
    relsEntries.push(
      `<Relationship Target="/Metadata/plate_1.png" Id="rel-4" Type="http://schemas.bambulab.com/package/2021/cover-thumbnail-middle"/>`,
      `<Relationship Target="/Metadata/plate_1_small.png" Id="rel-5" Type="http://schemas.bambulab.com/package/2021/cover-thumbnail-small"/>`
    );
  }
  files["_rels/.rels"] = strToU8(
    `<?xml version="1.0" encoding="UTF-8"?>` +
      `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
      relsEntries.join("") +
      `</Relationships>`
  );

  files["3D/3dmodel.model"] = strToU8(
    `<?xml version="1.0" encoding="UTF-8"?>` +
      `<model unit="millimeter" xml:lang="en-US" xmlns="http://schemas.microsoft.com/3dmanufacturing/core/2015/02">` +
      `<metadata name="Application">InfoFlow Web Slicer</metadata>` +
      `<resources/>` +
      `<build/>` +
      `</model>`
  );

  const slicePlateXml: string[] = [];
  const modelSettingsXml: string[] = [];
  const filamentSequence: Record<
    string,
    { nozzle_sequence: number[]; optimal_assignment: number[]; sequence: number[] }
  > = {};

  const resolvedBedPlateType =
    options?.bedPlateType ?? plates[0]?.bedPlateType ?? "textured_pei";
  const resolvedBedType = bedPlateTypeTo3mfBedType(resolvedBedPlateType);

  for (const plate of plates) {
    const num = plate.plateIndex + 1;
    const gcodeBytes = strToU8(plate.gcode);
    const gcodeMd5 = md5Bytes(gcodeBytes).toLowerCase();
    const thumb = thumbnails?.get(plate.plateIndex) ?? FALLBACK_PNG;
    const smallThumb = options?.smallThumbnails?.get(plate.plateIndex) ?? thumb;
    const noLightThumb = options?.noLightThumbnails?.get(plate.plateIndex) ?? thumb;
    const bedType = bedPlateTypeTo3mfBedType(
      options?.bedPlateType ?? plate.bedPlateType ?? resolvedBedPlateType
    );

    files[`Metadata/plate_${num}.gcode`] = gcodeBytes;
    files[`Metadata/plate_${num}.gcode.md5`] = strToU8(gcodeMd5);
    files[`Metadata/plate_${num}.png`] = [thumb, { level: 0 }];
    files[`Metadata/plate_${num}_small.png`] = [smallThumb, { level: 0 }];
    if (variant === "flashforge") {
      files[`Metadata/plate_no_light_${num}.png`] = [noLightThumb, { level: 0 }];
    }

    const filamentIds = plate.stats.perFilament.map((f) => f.slot);
    const filamentColors = plate.stats.perFilament.map((f) => f.color);
    const filamentMaps =
      filamentIds.length > 0 ? filamentIds.map((id) => id + 1).join(" ") : "1";
    const bboxAll = computeBboxAll(plate, printer);
    const features = analyzePlateFeatures(plate, process);

    const plateJson = {
      bbox_all: bboxAll,
      bbox_objects: plate.objectsMeta.map((o) => ({
        id: o.id,
        name: o.name,
        bbox: o.bbox,
      })),
      bed_type: bedType,
      filament_colors: filamentColors,
      filament_ids: filamentIds,
      first_extruder: filamentIds[0] ?? 0,
      is_seq_print: false,
      nozzle_diameter: printer.nozzleDiameter,
      version: 2,
    };
    files[`Metadata/plate_${num}.json`] = strToU8(JSON.stringify(plateJson));

    filamentSequence[`plate_${num}`] = {
      nozzle_sequence: [0],
      optimal_assignment: filamentIds.length > 0 ? filamentIds : [0],
      sequence: filamentIds.length > 0 ? filamentIds.map((id) => id + 1) : [1],
    };

    const objSliceXml = plate.objectsMeta
      .map(
        (o) =>
          `    <object identify_id="${o.id}" name="${xmlEscape(o.name)}" skipped="false"/>`
      )
      .join("\n");

    const filXml = plate.stats.perFilament
      .map((f) => {
        const usedForSupport =
          features.supportSlots.has(f.slot) ||
          (features.hasSupport &&
            features.supportSlots.size === 0 &&
            f.slot === (filamentIds[0] ?? 0));
        return `    <filament id="${f.slot + 1}" tray_info_idx="" type="${xmlEscape(f.material)}" color="${xmlEscape(f.color)}" used_m="${(f.lengthMm / 1000).toFixed(3)}" used_g="${f.weightG.toFixed(2)}" group_id="0" nozzle_diameter="${printer.nozzleDiameter.toFixed(2)}" volume_type="Standard" used_for_object="true" used_for_support="${usedForSupport ? "true" : "false"}"/>`;
      })
      .join("\n");

    const maxLayerIdx = Math.max(0, plate.stats.layerCount - 1);
    const firstFilList = filamentIds.length > 0 ? filamentIds.join(" ") : "0";
    const totalLengthM = (plate.stats.filamentLengthMm / 1000).toFixed(3);
    const predictionSec = Math.max(0, Math.round(plate.stats.estimatedSeconds));

    slicePlateXml.push(
      `  <plate>\n` +
        `    <metadata key="index" value="${num}"/>\n` +
        `    <metadata key="extruder_type" value="0"/>\n` +
        `    <metadata key="printer_model_id" value="${xmlEscape(printer.modelCode)}"/>\n` +
        `    <metadata key="nozzle_diameters" value="${printer.nozzleDiameter}"/>\n` +
        `    <metadata key="timelapse_type" value="0"/>\n` +
        `    <metadata key="gcode_file" value="Metadata/plate_${num}.gcode"/>\n` +
        `    <metadata key="prediction" value="${predictionSec}"/>\n` +
        `    <metadata key="weight" value="${plate.stats.filamentWeightG.toFixed(2)}"/>\n` +
        `    <metadata key="length" value="${totalLengthM}"/>\n` +
        `    <metadata key="layer_count" value="${plate.stats.layerCount}"/>\n` +
        `    <metadata key="bed_type" value="${xmlEscape(bedType)}"/>\n` +
        `    <metadata key="bbox_all" value="${bboxAll.map((v) => v.toFixed(2)).join(" ")}"/>\n` +
        `    <metadata key="has_wipe_tower" value="${features.hasWipeTower ? "true" : "false"}"/>\n` +
        `    <metadata key="support_used" value="${features.hasSupport ? "true" : "false"}"/>\n` +
        `    <metadata key="label_object_enabled" value="${(process.excludeObject ?? printer.supportsExcludeObject ?? false) ? "true" : "false"}"/>\n` +
        `    <metadata key="filament_maps" value="${filamentMaps}"/>\n` +
        (objSliceXml ? `${objSliceXml}\n` : "") +
        (filXml ? `${filXml}\n` : "") +
        `    <nozzle id="0" extruder_id="1" nozzle_diameter="${printer.nozzleDiameter}" volume_type="Standard"/>\n` +
        `    <layer_filament_lists>\n` +
        `      <layer_filament_list filament_list="${firstFilList}" layer_ranges="0 ${maxLayerIdx}"/>\n` +
        `    </layer_filament_lists>\n` +
        `  </plate>`
    );

    modelSettingsXml.push(
      `  <plate>\n` +
        `    <metadata key="plater_id" value="${num}"/>\n` +
        `    <metadata key="plater_name" value=""/>\n` +
        `    <metadata key="locked" value="false"/>\n` +
        `    <metadata key="filament_map_mode" value="Auto For Flush"/>\n` +
        `    <metadata key="filament_maps" value="${filamentMaps}"/>\n` +
        `    <metadata key="gcode_file" value="Metadata/plate_${num}.gcode"/>\n` +
        `    <metadata key="thumbnail_file" value="Metadata/plate_${num}.png"/>\n` +
        (variant === "flashforge"
          ? `    <metadata key="thumbnail_no_light_file" value="Metadata/plate_no_light_${num}.png"/>\n`
          : "") +
        `    <metadata key="pattern_bbox_file" value="Metadata/plate_${num}.json"/>\n` +
        `  </plate>`
    );

    const objEntries = plate.objectsMeta
      .map(
        (o) =>
          `  <object id="${o.id}"><metadata key="name" value="${xmlEscape(o.name)}"/></object>`
      )
      .join("\n");
    if (objEntries) modelSettingsXml.push(objEntries);
  }

  const headerXml =
    variant === "bambu"
      ? `  <header>\n` +
        `    <header_item key="X-BBL-Client-Type" value="slicer"/>\n` +
        `    <header_item key="X-BBL-Client-Version" value="02.09.02.62"/>\n` +
        `  </header>\n`
      : `  <header>\n` +
        `    <header_item key="Generator" value="InfoFlow Web Slicer"/>\n` +
        `    <header_item key="ProfileFormat" value="orca-flashforge"/>\n` +
        `  </header>\n`;

  files["Metadata/slice_info.config"] = strToU8(
    `<?xml version="1.0" encoding="UTF-8"?>\n` +
      `<config>\n` +
      headerXml +
      `${slicePlateXml.join("\n")}\n` +
      `</config>\n`
  );

  files["Metadata/model_settings.config"] = strToU8(
    `<?xml version="1.0" encoding="UTF-8"?>\n<config>\n${modelSettingsXml.join("\n")}\n</config>\n`
  );

  files["Metadata/filament_sequence.json"] = strToU8(JSON.stringify(filamentSequence));

  files["Metadata/project_settings.config"] = strToU8(
    JSON.stringify(
      buildProjectSettings(printer, filaments, process, resolvedBedType),
      null,
      2
    )
  );

  return zipSync(files, { level: 2 });
}

/**
 * Packages one or more sliced plates into a Bambu Studio / OrcaSlicer compatible `.gcode.3mf` archive.
 * Strictly compatible with InfoFlow's `agent/crates/bambulab/src/threemf.rs` (`inspect_3mf`).
 */
export function packageBambu3mf(
  plates: PlateSliceOutput[],
  printer: PrinterProfile,
  filaments: FilamentProfile[],
  process: ProcessProfile,
  thumbnails?: Map<number, Uint8Array>,
  options?: Package3mfOptions
): Uint8Array {
  return package3mfInternal(
    plates,
    printer,
    filaments,
    process,
    "bambu",
    thumbnails,
    options
  );
}

/**
 * Packages one or more sliced plates into an Orca/FlashForge-compatible `.gcode.3mf` archive
 * without Bambu-only `X-BBL-*` headers or Bambu schema relationships.
 */
export function packageFlashForge3mf(
  plates: PlateSliceOutput[],
  printer: PrinterProfile,
  filaments: FilamentProfile[],
  process: ProcessProfile,
  thumbnails?: Map<number, Uint8Array>,
  options?: Package3mfOptions
): Uint8Array {
  return package3mfInternal(
    plates,
    printer,
    filaments,
    process,
    "flashforge",
    thumbnails,
    options
  );
}

export function packageFlashForgeOutput(
  plate: PlateSliceOutput,
  printer: PrinterProfile,
  filaments: FilamentProfile[],
  process: ProcessProfile,
  thumbnails?: Map<number, Uint8Array>,
  options?: Package3mfOptions
): { data: Uint8Array; filenameExt: ".gcode" | ".gcode.3mf"; mime: string } {
  if (printer.outputFormat === "gcode.3mf") {
    return {
      data: packageFlashForge3mf(
        [plate],
        printer,
        filaments,
        process,
        thumbnails,
        options
      ),
      filenameExt: ".gcode.3mf",
      mime: "application/vnd.ms-package.3dmanufacturing-3dmodel+xml",
    };
  }
  return {
    data: strToU8(plate.gcode),
    filenameExt: ".gcode",
    mime: "text/x-gcode",
  };
}
