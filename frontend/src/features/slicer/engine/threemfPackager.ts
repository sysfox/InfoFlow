import { zipSync, strToU8 } from "fflate";
import { md5Bytes } from "./md5";
import type { FilamentProfile, PlateSliceOutput, PrinterProfile, ProcessProfile } from "./types";

// Minimal valid 1x1 transparent PNG fallback when headless/WebGL thumbnail capture is unavailable.
const FALLBACK_PNG = new Uint8Array([
  0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d,
  0x49, 0x48, 0x44, 0x52, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
  0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4, 0x89, 0x00, 0x00, 0x00,
  0x0d, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
  0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00, 0x00, 0x00, 0x00, 0x49,
  0x45, 0x4e, 0x44, 0xae, 0x42, 0x60, 0x82,
]);

function xmlEscape(s: string): string {
  return s
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;");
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
  thumbnails?: Map<number, Uint8Array>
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

  files["_rels/.rels"] = strToU8(
    `<?xml version="1.0" encoding="UTF-8"?>` +
      `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
      `<Relationship Target="/3D/3dmodel.model" Id="rel-1" Type="http://schemas.microsoft.com/3dmanufacturing/2013/01/3dmodel"/>` +
      `<Relationship Target="/Metadata/plate_1.png" Id="rel-2" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/thumbnail"/>` +
      `<Relationship Target="/Metadata/plate_1.png" Id="rel-4" Type="http://schemas.bambulab.com/package/2021/cover-thumbnail-middle"/>` +
      `<Relationship Target="/Metadata/plate_1_small.png" Id="rel-5" Type="http://schemas.bambulab.com/package/2021/cover-thumbnail-small"/>` +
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

  for (const plate of plates) {
    const num = plate.plateIndex + 1;
    const gcodeBytes = strToU8(plate.gcode);
    const gcodeMd5 = md5Bytes(gcodeBytes).toUpperCase();
    const thumb = thumbnails?.get(plate.plateIndex) ?? FALLBACK_PNG;

    files[`Metadata/plate_${num}.gcode`] = gcodeBytes;
    files[`Metadata/plate_${num}.gcode.md5`] = strToU8(gcodeMd5);
    files[`Metadata/plate_${num}.png`] = [thumb, { level: 0 }];
    files[`Metadata/plate_${num}_small.png`] = [thumb, { level: 0 }];

    const filamentIds = plate.stats.perFilament.map((f) => f.slot);
    const filamentColors = plate.stats.perFilament.map((f) => f.color);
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
    const bboxAll = Number.isFinite(minX)
      ? [minX, minY, maxX, maxY]
      : [0, 0, printer.bedWidth, printer.bedDepth];

    const plateJson = {
      bbox_all: bboxAll,
      bbox_objects: plate.objectsMeta.map((o) => ({
        id: o.id,
        name: o.name,
        bbox: o.bbox,
      })),
      bed_type: "textured_plate",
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
      .map(
        (f) =>
          `    <filament id="${f.slot + 1}" tray_info_idx="" type="${xmlEscape(f.material)}" color="${xmlEscape(f.color)}" used_m="${(f.lengthMm / 1000).toFixed(3)}" used_g="${f.weightG.toFixed(2)}" group_id="0" nozzle_diameter="${printer.nozzleDiameter.toFixed(2)}" volume_type="Standard" used_for_object="true" used_for_support="false"/>`
      )
      .join("\n");

    const maxLayerIdx = Math.max(0, plate.stats.layerCount - 1);
    const firstFilList = filamentIds.length > 0 ? filamentIds.join(" ") : "0";
    slicePlateXml.push(
      `  <plate>\n` +
        `    <metadata key="index" value="${num}"/>\n` +
        `    <metadata key="extruder_type" value="0"/>\n` +
        `    <metadata key="printer_model_id" value="${xmlEscape(printer.modelCode)}"/>\n` +
        `    <metadata key="nozzle_diameters" value="${printer.nozzleDiameter}"/>\n` +
        `    <metadata key="timelapse_type" value="0"/>\n` +
        `    <metadata key="prediction" value="${plate.stats.estimatedSeconds}"/>\n` +
        `    <metadata key="weight" value="${plate.stats.filamentWeightG.toFixed(2)}"/>\n` +
        `    <metadata key="support_used" value="${process.support.enabled ? "true" : "false"}"/>\n` +
        `    <metadata key="label_object_enabled" value="true"/>\n` +
        `    <metadata key="filament_maps" value="1"/>\n` +
        (objSliceXml ? `${objSliceXml}\n` : "") +
        `${filXml}\n` +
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
        `    <metadata key="filament_maps" value="1"/>\n` +
        `    <metadata key="gcode_file" value="Metadata/plate_${num}.gcode"/>\n` +
        `    <metadata key="thumbnail_file" value="Metadata/plate_${num}.png"/>\n` +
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

  files["Metadata/slice_info.config"] = strToU8(
    `<?xml version="1.0" encoding="UTF-8"?>\n` +
      `<config>\n` +
      `  <header>\n` +
      `    <header_item key="X-BBL-Client-Type" value="slicer"/>\n` +
      `    <header_item key="X-BBL-Client-Version" value="02.09.02.62"/>\n` +
      `  </header>\n` +
      `${slicePlateXml.join("\n")}\n` +
      `</config>\n`
  );

  files["Metadata/model_settings.config"] = strToU8(
    `<?xml version="1.0" encoding="UTF-8"?>\n<config>\n${modelSettingsXml.join("\n")}\n</config>\n`
  );

  files["Metadata/filament_sequence.json"] = strToU8(JSON.stringify(filamentSequence));

  files["Metadata/project_settings.config"] = strToU8(
    JSON.stringify(
      {
        generator: "InfoFlow Web Slicer",
        printer_model: printer.modelCode,
        nozzle_diameter: [printer.nozzleDiameter],
        layer_height: process.quality.layerHeight,
        initial_layer_print_height: process.quality.firstLayerHeight,
        wall_loops: process.strength.wallLoops,
        top_shell_layers: process.strength.topShellLayers,
        bottom_shell_layers: process.strength.bottomShellLayers,
        sparse_infill_density: `${process.strength.infillDensityPct}%`,
        sparse_infill_pattern: process.strength.infillPattern,
        enable_support: process.support.enabled ? "1" : "0",
        support_type: process.support.type,
        filament_type: filaments.map((f) => f.material),
        filament_colour: filaments.map((f) => f.color),
      },
      null,
      2
    )
  );

  return zipSync(files, { level: 2 });
}

export function packageFlashForgeOutput(
  plate: PlateSliceOutput,
  printer: PrinterProfile,
  filaments: FilamentProfile[],
  process: ProcessProfile,
  thumbnails?: Map<number, Uint8Array>
): { data: Uint8Array; filenameExt: ".gcode" | ".gcode.3mf"; mime: string } {
  if (printer.outputFormat === "gcode.3mf") {
    return {
      data: packageBambu3mf([plate], printer, filaments, process, thumbnails),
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
