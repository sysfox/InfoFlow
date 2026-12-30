export type CustomFieldType =
  | "text"
  | "number"
  | "date"
  | "select"
  | "multi_select"
  | "checkbox"
  | "url"
  | "user";

export interface CustomFieldOption {
  value: string;
  label: string;
  color?: string;
}

export interface CustomFieldDef {
  id: string;
  workspace_id: string;
  project_id: string;
  name: string;
  field_key: string;
  field_type: CustomFieldType;
  options: CustomFieldOption[];
  is_required: boolean;
  position: string;
  created_by: string | null;
  created_at: string;
  updated_at: string;
}

export interface IssueCustomFieldValue {
  field_id: string;
  field_key: string;
  name: string;
  field_type: CustomFieldType;
  options: CustomFieldOption[];
  is_required: boolean;
  position: string;
  value: unknown;
  updated_by: string | null;
  updated_at: string | null;
}

export interface CreateFieldDefPayload {
  name: string;
  field_key: string;
  field_type: CustomFieldType;
  options?: CustomFieldOption[];
  is_required?: boolean;
  position?: string;
}

export interface UpsertFieldValueEntry {
  field_id: string;
  value: unknown;
}

export type CustomFieldsTFn = (key: string, options?: Record<string, unknown>) => string;
