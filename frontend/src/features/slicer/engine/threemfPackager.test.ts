import { strFromU8, strToU8, unzipSync } from "fflate";
import { describe, expect, it } from "vitest";
import { md5Bytes } from "./md5";
import {
  BUILTIN_FILAMENT_PROFILES,
  BUILTIN_PROCESS_PROFILES,
  matchPrinterProfile,
} from "./profiles";
import {
  bedPlateTypeTo3mfBedType,
  packageBambu3mf,
  packageFlashForgeOutput,
} from "./threemfPackager";
import { LINE_TYPE_TO_ID, type PlateSliceOutput } from "./types";

function makeSamplePlate(overrides?: Partial<PlateSliceOutput>): PlateSliceOutput {
  const gcode = "; HEADER_BLOCK_START\nG1 X10 Y10 E1\n";
  return {
    plateIndex: 0,
    gcode,
    bedWidth: 256,
    bedDepth: 256,
    bedPlateType: "smooth_pei",
    objectsMeta: [{ id: 1, name: "Cube & Part", bbox: [10, 20, 60, 80] }],
    stats: {
      layerCount: 10,
      estimatedSeconds: 1234.6,
      filamentLengthMm: 2500,
      filamentWeightG: 7.5,
      filamentCost: 0.15,
      segmentCount: 3,
      warnings: [],
      perFilament: [
        {
          slot: 0,
          name: "PLA Blue",
          material: "PLA",
          color: "#3b82f6",
          lengthMm: 2000,
          weightG: 6.0,
        },
        {
          slot: 1,
          name: "Support PLA",
          material: "PLA-S",
          color: "#f1f5f9",
          lengthMm: 500,
          weightG: 1.5,
        },
      ],
    },
    preview: {
      positions: new Float32Array([
        10, 10, 0.2, 20, 10, 0.2,
        20, 10, 0.2, 30, 10, 0.2,
        30, 10, 0.2, 40, 10, 0.2,
      ]),
      lineTypes: new Uint8Array([
        LINE_TYPE_TO_ID.outer_wall,
        LINE_TYPE_TO_ID.support,
        LINE_TYPE_TO_ID.wipe_tower,
      ]),
      filamentSlots: new Uint8Array([0, 1, 0]),
      speeds: new Float32Array([100, 100, 100]),
      layerOffsets: new Uint32Array([0, 3]),
      layerZ: new Float32Array([0.2]),
    },
    ...overrides,
  };
}

describe("threemfPackager", () => {
  it("maps bedPlateType to 3MF bed_type values", () => {
    expect(bedPlateTypeTo3mfBedType("textured_pei")).toBe("textured_plate");
    expect(bedPlateTypeTo3mfBedType("smooth_pei")).toBe("hot_plate");
    expect(bedPlateTypeTo3mfBedType("cool_plate")).toBe("cool_plate");
    expect(bedPlateTypeTo3mfBedType("engineering")).toBe("eng_plate");
  });

  it("packages Bambu .gcode.3mf with lowercase MD5, real bed type, slice_info fields, and project_settings", () => {
    const plate = makeSamplePlate();
    const printer = matchPrinterProfile("bambulab", "P1S");
    const filaments = [BUILTIN_FILAMENT_PROFILES[0], BUILTIN_FILAMENT_PROFILES[28]];
    const process = BUILTIN_PROCESS_PROFILES[3];
    const mainThumb = new Uint8Array([1, 2, 3, 4]);
    const smallThumb = new Uint8Array([5, 6, 7, 8]);

    const zipBytes = packageBambu3mf(
      [plate],
      printer,
      filaments,
      process,
      new Map([[0, mainThumb]]),
      { smallThumbnails: new Map([[0, smallThumb]]) }
    );
    const entries = unzipSync(zipBytes);

    const contentTypes = strFromU8(entries["[Content_Types].xml"]);
    expect(contentTypes).toContain('Extension="gcode" ContentType="text/x.gcode"');

    const md5Text = strFromU8(entries["Metadata/plate_1.gcode.md5"]);
    const expectedMd5 = md5Bytes(strToU8(plate.gcode)).toLowerCase();
    expect(md5Text).toBe(expectedMd5);
    expect(md5Text).toMatch(/^[0-9a-f]{32}$/);

    expect(Array.from(entries["Metadata/plate_1.png"])).toEqual([1, 2, 3, 4]);
    expect(Array.from(entries["Metadata/plate_1_small.png"])).toEqual([5, 6, 7, 8]);

    const plateJson = JSON.parse(strFromU8(entries["Metadata/plate_1.json"]));
    expect(plateJson.bed_type).toBe("hot_plate");
    expect(plateJson.bbox_all).toEqual([10, 20, 60, 80]);

    const sliceInfo = strFromU8(entries["Metadata/slice_info.config"]);
    expect(sliceInfo).toContain('key="X-BBL-Client-Type" value="slicer"');
    expect(sliceInfo).toContain('key="prediction" value="1235"');
    expect(sliceInfo).toContain('key="weight" value="7.50"');
    expect(sliceInfo).toContain('key="length" value="2.500"');
    expect(sliceInfo).toContain('key="layer_count" value="10"');
    expect(sliceInfo).toContain('key="filament_maps" value="1 2"');
    expect(sliceInfo).toContain('key="gcode_file" value="Metadata/plate_1.gcode"');
    expect(sliceInfo).toContain('key="has_wipe_tower" value="true"');
    expect(sliceInfo).toContain('key="support_used" value="true"');
    expect(sliceInfo).toContain('key="bbox_all" value="10.00 20.00 60.00 80.00"');
    expect(sliceInfo).toContain('id="1" tray_info_idx="" type="PLA" color="#3b82f6"');
    expect(sliceInfo).toContain('id="2" tray_info_idx="" type="PLA-S" color="#f1f5f9"');
    expect(sliceInfo).toMatch(/id="1"[^>]*used_for_support="false"/);
    expect(sliceInfo).toMatch(/id="2"[^>]*used_for_support="true"/);

    const projectSettings = JSON.parse(strFromU8(entries["Metadata/project_settings.config"]));
    expect(projectSettings.printer_model).toBe("C12");
    expect(projectSettings.bed_type).toBe("hot_plate");
    expect(projectSettings.hot_plate_temp).toEqual([filaments[0].bedTemp, filaments[1].bedTemp]);
    expect(projectSettings.hot_plate_temp_initial_layer).toEqual([
      filaments[0].bedTempFirstLayer,
      filaments[1].bedTempFirstLayer,
    ]);
    expect(projectSettings.textured_plate_temp).toEqual([0, 0]);
    expect(projectSettings.use_relative_e_distances).toBe("0");
    expect(projectSettings.outer_wall_acceleration).toBe(5000);
    expect(projectSettings.sparse_infill_pattern).toBe("gyroid");
  });

  it("decouples FlashForge .gcode.3mf from Bambu X-BBL headers and emits plate_no_light_1.png", () => {
    const plate = makeSamplePlate({ bedPlateType: "engineering" });
    const printer = matchPrinterProfile("flashforge", "Adventurer5M");
    const filaments = [BUILTIN_FILAMENT_PROFILES[0]];
    const process = BUILTIN_PROCESS_PROFILES[3];
    const thumb140 = new Uint8Array([9, 8, 7]);
    const noLight = new Uint8Array([6, 5, 4]);

    const out = packageFlashForgeOutput(
      plate,
      printer,
      filaments,
      process,
      new Map([[0, thumb140]]),
      { noLightThumbnails: new Map([[0, noLight]]) }
    );
    expect(out.filenameExt).toBe(".gcode.3mf");

    const entries = unzipSync(out.data);
    const sliceInfo = strFromU8(entries["Metadata/slice_info.config"]);
    const rels = strFromU8(entries["_rels/.rels"]);
    expect(sliceInfo).not.toContain("X-BBL-");
    expect(sliceInfo).toContain('key="ProfileFormat" value="orca-flashforge"');
    expect(rels).not.toContain("schemas.bambulab.com");
    expect(Array.from(entries["Metadata/plate_1.png"])).toEqual([9, 8, 7]);
    expect(Array.from(entries["Metadata/plate_no_light_1.png"])).toEqual([6, 5, 4]);

    const plateJson = JSON.parse(strFromU8(entries["Metadata/plate_1.json"]));
    expect(plateJson.bed_type).toBe("eng_plate");

    const projectSettings = JSON.parse(strFromU8(entries["Metadata/project_settings.config"]));
    expect(projectSettings.use_relative_e_distances).toBe("1");
    expect(projectSettings.eng_plate_temp).toEqual([filaments[0].bedTemp]);
    expect(projectSettings.textured_plate_temp).toEqual([0]);
  });

  it("outputs plain .gcode for legacy FlashForge printers", () => {
    const plate = makeSamplePlate();
    const printer = matchPrinterProfile("flashforge", "Adventurer3");
    const out = packageFlashForgeOutput(
      plate,
      printer,
      [BUILTIN_FILAMENT_PROFILES[0]],
      BUILTIN_PROCESS_PROFILES[3]
    );
    expect(out.filenameExt).toBe(".gcode");
    expect(out.mime).toBe("text/x-gcode");
    expect(strFromU8(out.data)).toBe(plate.gcode);
  });
});
