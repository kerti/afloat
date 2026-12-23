import { useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import type { ApiError, OffsiteSettings, SaveOffsiteRequest } from "@/api/client";
import { errorMessage } from "@/api/errors";
import { useRemoveOffsiteSettings, useSaveOffsiteSettings } from "@/api/queries";
import { CheckboxRow } from "@/components/CheckboxRow";
import { Field, Form } from "@/components/Form";
import { PasswordField } from "@/components/settings/BackupDialogs";
import { passwordCodes } from "@/lib/backups";
import { BodyText, FieldError, FieldHint, WarningText } from "@/components/Text";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";

// The two forms of the off-site storage page (#329; ADR 0007, Off-site
// storage). Every secret the person types (the two keys, the passphrase, their
// password) lives in the state of the form that asked for it and in the one
// request that sends it: not in the query cache (`gcTime: 0` on both writes),
// not in a URL, a toast, a log or storage, and gone when the dialog closes or
// the save answers. The API never returns one, so a field for a secret that is
// already stored starts blank and a blank one keeps it.

type FieldName =
  | "endpoint"
  | "bucket_name"
  | "region"
  | "access_key_id"
  | "secret_access_key"
  | "passphrase"
  | "passphrase_again";

const endpointPattern = /^https?:\/\/\S+$/;
const bucketPattern = /^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$/;
const regionPattern = /^[A-Za-z0-9._-]+$/;
const passphraseMin = 12;

// What the person typed. The passphrase is never trimmed (used exactly as
// typed), so a stray space is the person's to remove.
type Values = {
  endpoint: string;
  bucket_name: string;
  region: string;
  path_style: boolean;
  access_key_id: string;
  secret_access_key: string;
  passphrase: string;
  passphrase_again: string;
  current_password: string;
};

const toForm = (s: OffsiteSettings): Values => ({
  endpoint: s.endpoint ?? "",
  bucket_name: s.bucket_name ?? "",
  region: s.region ?? "",
  path_style: s.path_style ?? false,
  access_key_id: "",
  secret_access_key: "",
  passphrase: "",
  passphrase_again: "",
  current_password: "",
});

// The client's checks mirror the server's, which still wins (ui-conventions,
// Forms). Null is fine.
function check(t: TFunction, field: FieldName, f: Values, stored: OffsiteSettings): string | null {
  switch (field) {
    case "endpoint":
      return endpointPattern.test(f.endpoint.trim()) ? null : t("offsite.errors.endpoint");
    case "bucket_name":
      return bucketPattern.test(f.bucket_name.trim()) ? null : t("offsite.errors.bucket");
    case "region":
      return regionPattern.test(f.region.trim()) ? null : t("offsite.errors.region");
    case "access_key_id":
      return f.access_key_id.trim() === "" && !stored.access_key_id_set
        ? t("offsite.errors.accessKey")
        : null;
    case "secret_access_key":
      return f.secret_access_key.trim() === "" && !stored.secret_access_key_set
        ? t("offsite.errors.secretKey")
        : null;
    case "passphrase":
      if (f.passphrase === "") {
        return stored.passphrase_set ? null : t("offsite.errors.passphraseRequired");
      }
      if (f.passphrase !== f.passphrase.trim()) return t("offsite.errors.passphraseSpace");
      return [...f.passphrase].length < passphraseMin ? t("offsite.errors.passphraseShort") : null;
    case "passphrase_again":
      return f.passphrase !== "" && f.passphrase_again !== f.passphrase
        ? t("offsite.errors.passphraseMismatch")
        : null;
  }
}

const fields: FieldName[] = [
  "endpoint",
  "bucket_name",
  "region",
  "access_key_id",
  "secret_access_key",
  "passphrase",
  "passphrase_again",
];

// A refusal that names one of this form's fields shows under it, in this
// form's own words for it.
function serverField(err: ApiError | null): FieldName | "current_password" | null {
  if (err?.code !== "VALIDATION") return null;
  const field = err.args.field;
  return typeof field === "string" &&
    (field === "current_password" || fields.includes(field as FieldName))
    ? (field as FieldName | "current_password")
    : null;
}

function serverMessage(t: TFunction, err: ApiError, field: FieldName | "current_password") {
  const rule = err.args.rule;
  switch (field) {
    case "endpoint":
      return t("offsite.errors.endpoint");
    case "bucket_name":
      return t("offsite.errors.bucket");
    case "region":
      return t("offsite.errors.region");
    case "access_key_id":
      return t("offsite.errors.accessKey");
    case "secret_access_key":
      return t("offsite.errors.secretKey");
    case "passphrase":
      if (rule === "pattern") return t("offsite.errors.passphraseSpace");
      if (rule === "min") return t("offsite.errors.passphraseShort");
      if (rule === "required") return t("offsite.errors.passphraseRequired");
      return errorMessage(t, err);
    default:
      return errorMessage(t, err);
  }
}

// One text field with its label, optional hint and error. `secret` makes it a
// password-type input that no browser is to fill or remember.
function OffsiteField({
  id,
  label,
  value,
  onChange,
  onBlur,
  disabled,
  error,
  hint,
  secret,
  newSecret,
  placeholder,
  inputMode,
}: {
  id: string;
  label: string;
  value: string;
  onChange: (v: string) => void;
  onBlur: () => void;
  disabled: boolean;
  error: string | null;
  hint?: string;
  secret?: boolean;
  // A new secret the Member may keep in a password manager (Uruni's marking).
  newSecret?: boolean;
  placeholder?: string;
  inputMode?: "url";
}) {
  const described = [hint && `${id}-hint`, error && `${id}-error`].filter(Boolean).join(" ");
  return (
    <Field>
      <Label htmlFor={id}>{label}</Label>
      <Input
        id={id}
        type={secret ? "password" : "text"}
        inputMode={inputMode}
        autoComplete={newSecret ? "new-password" : "off"}
        autoCapitalize="none"
        autoCorrect="off"
        spellCheck={false}
        placeholder={placeholder}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        onBlur={onBlur}
        disabled={disabled}
        aria-invalid={error ? true : undefined}
        aria-describedby={described || undefined}
      />
      {hint && <FieldHint id={`${id}-hint`}>{hint}</FieldHint>}
      {error && <FieldError id={`${id}-error`}>{error}</FieldError>}
    </Field>
  );
}

// Set up, or change, the Household's off-site storage: one dialog, since it has
// nine fields (a proposal the maintainer is to confirm on the phone preview).
// The password confirms the change (D2). `onDone` is told whether this was the
// first save.
export function OffsiteSetupDialog({
  settings,
  onClose,
  onStart,
  onDone,
}: {
  settings: OffsiteSettings;
  onClose: () => void;
  // The request is about to run: the page keeps this dialog up until it is
  // closed, even if history takes its param away meanwhile.
  onStart: () => void;
  onDone: (first: boolean) => void;
}) {
  const { t } = useTranslation();
  const save = useSaveOffsiteSettings();
  const [form, setForm] = useState(() => toForm(settings));
  // A field's error shows once it was edited and left, and all at once on submit.
  const [touched, setTouched] = useState<ReadonlySet<FieldName>>(new Set());
  const [submitted, setSubmitted] = useState(false);
  const stored = toForm(settings);
  const err = save.error;
  const serverOn = serverField(err);
  const passwordMessage =
    err && (passwordCodes.has(err.code) || serverOn === "current_password")
      ? errorMessage(t, err)
      : null;
  const formMessage = err && !passwordMessage && serverOn === null ? errorMessage(t, err) : null;

  const set = <K extends keyof Values>(key: K, value: Values[K]) => {
    setForm((f) => ({ ...f, [key]: value }));
    if (err) save.reset();
  };
  const touch = (field: FieldName) => setTouched((s) => new Set(s).add(field));
  const shown = (field: FieldName): string | null => {
    if (serverOn === field && err) return serverMessage(t, err, field);
    return submitted || touched.has(field) ? check(t, field, form, settings) : null;
  };

  const changed =
    !settings.configured ||
    form.endpoint.trim() !== stored.endpoint ||
    form.bucket_name.trim() !== stored.bucket_name ||
    form.region.trim() !== stored.region ||
    form.path_style !== stored.path_style ||
    form.access_key_id !== "" ||
    form.secret_access_key !== "" ||
    form.passphrase !== "";

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    if (save.isPending || form.current_password === "") return;
    setSubmitted(true);
    if (fields.some((f) => check(t, f, form, settings) !== null)) return;
    const body: SaveOffsiteRequest = {
      endpoint: form.endpoint.trim(),
      bucket_name: form.bucket_name.trim(),
      region: form.region.trim(),
      path_style: form.path_style,
      current_password: form.current_password,
    };
    // A secret left blank is left out, which keeps the stored one.
    if (form.access_key_id.trim() !== "") body.access_key_id = form.access_key_id.trim();
    if (form.secret_access_key.trim() !== "")
      body.secret_access_key = form.secret_access_key.trim();
    if (form.passphrase !== "") body.passphrase = form.passphrase;
    onStart();
    save
      .mutateAsync(body)
      .then(() => {
        // The request is done with: let go of what it held before anything else.
        save.reset();
        onDone(!settings.configured);
      })
      .catch(() => {
        // The error is on the mutation; it shows under its field or above the footer.
      });
  }

  const keyHint = (isSet: boolean) => (isSet ? t("offsite.form.keySetHint") : undefined);
  const kept = (isSet: boolean) => (isSet ? t("offsite.form.keptPlaceholder") : undefined);
  return (
    <Dialog open onOpenChange={(o) => !o && !save.isPending && onClose()}>
      <DialogContent
        closeLabel={t("dialog.close")}
        // As the Restore dialog: a stray tap closes it only until the password is
        // being typed.
        onInteractOutside={(e) => {
          if (form.current_password !== "" || save.isPending) e.preventDefault();
        }}
        onEscapeKeyDown={(e) => {
          if (save.isPending) e.preventDefault();
        }}
      >
        <Form onSubmit={onSubmit}>
          <DialogHeader>
            <DialogTitle>
              {settings.configured ? t("offsite.form.changeTitle") : t("offsite.form.setupTitle")}
            </DialogTitle>
          </DialogHeader>
          <FieldHint>{t("offsite.form.setupBody")}</FieldHint>
          <OffsiteField
            id="offsite-endpoint"
            label={t("offsite.form.endpoint")}
            placeholder={t("offsite.form.endpointPlaceholder")}
            inputMode="url"
            value={form.endpoint}
            onChange={(v) => set("endpoint", v)}
            onBlur={() => form.endpoint !== stored.endpoint && touch("endpoint")}
            disabled={save.isPending}
            error={shown("endpoint")}
          />
          <OffsiteField
            id="offsite-bucket"
            label={t("offsite.form.bucket")}
            hint={t("offsite.form.bucketHint")}
            placeholder={t("offsite.form.bucketPlaceholder")}
            value={form.bucket_name}
            onChange={(v) => set("bucket_name", v)}
            onBlur={() => form.bucket_name !== stored.bucket_name && touch("bucket_name")}
            disabled={save.isPending}
            error={shown("bucket_name")}
          />
          <OffsiteField
            id="offsite-region"
            label={t("offsite.form.region")}
            placeholder={t("offsite.form.regionPlaceholder")}
            value={form.region}
            onChange={(v) => set("region", v)}
            onBlur={() => form.region !== stored.region && touch("region")}
            disabled={save.isPending}
            error={shown("region")}
          />
          <Field>
            <CheckboxRow
              className="justify-start"
              checked={form.path_style}
              onChange={(v) => set("path_style", v)}
            >
              {t("offsite.form.pathStyle")}
            </CheckboxRow>
            <FieldHint>{t("offsite.form.pathStyleHint")}</FieldHint>
          </Field>
          <OffsiteField
            id="offsite-access-key"
            label={t("offsite.form.accessKey")}
            hint={keyHint(settings.access_key_id_set)}
            placeholder={kept(settings.access_key_id_set)}
            secret
            value={form.access_key_id}
            onChange={(v) => set("access_key_id", v)}
            onBlur={() => form.access_key_id !== "" && touch("access_key_id")}
            disabled={save.isPending}
            error={shown("access_key_id")}
          />
          <OffsiteField
            id="offsite-secret-key"
            label={t("offsite.form.secretKey")}
            hint={keyHint(settings.secret_access_key_set)}
            placeholder={kept(settings.secret_access_key_set)}
            secret
            value={form.secret_access_key}
            onChange={(v) => set("secret_access_key", v)}
            onBlur={() => form.secret_access_key !== "" && touch("secret_access_key")}
            disabled={save.isPending}
            error={shown("secret_access_key")}
          />
          <OffsiteField
            id="offsite-passphrase"
            label={t("offsite.form.passphrase")}
            hint={
              settings.passphrase_set
                ? t("offsite.form.passphraseSetHint")
                : t("offsite.form.passphraseHint")
            }
            placeholder={kept(settings.passphrase_set)}
            secret
            newSecret
            value={form.passphrase}
            onChange={(v) => {
              set("passphrase", v);
              if (v === "") set("passphrase_again", "");
            }}
            onBlur={() => form.passphrase !== "" && touch("passphrase")}
            disabled={save.isPending}
            error={shown("passphrase")}
          />
          {form.passphrase !== "" && (
            <OffsiteField
              id="offsite-passphrase-again"
              label={t("offsite.form.passphraseAgain")}
              secret
              newSecret
              value={form.passphrase_again}
              onChange={(v) => set("passphrase_again", v)}
              onBlur={() => form.passphrase_again !== "" && touch("passphrase_again")}
              disabled={save.isPending}
              error={shown("passphrase_again")}
            />
          )}
          <BodyText>{t("offsite.passphraseWarning")}</BodyText>
          <PasswordField
            id="offsite-password"
            value={form.current_password}
            onChange={(v) => set("current_password", v)}
            disabled={save.isPending}
            error={passwordMessage}
          />
          {formMessage && <FieldError>{formMessage}</FieldError>}
          <DialogFooter>
            <Button
              type="submit"
              disabled={save.isPending || form.current_password === "" || !changed}
            >
              {save.isPending ? t("offsite.form.saving") : t("offsite.form.save")}
            </Button>
          </DialogFooter>
        </Form>
      </DialogContent>
    </Dialog>
  );
}

// Remove the settings: the password, then the keys and passphrase are
// forgotten and uploads stop. Nothing at the destination is touched (the
// copy says so).
export function OffsiteRemoveDialog({
  onClose,
  onStart,
  onDone,
}: {
  onClose: () => void;
  onStart: () => void;
  onDone: () => void;
}) {
  const { t } = useTranslation();
  const remove = useRemoveOffsiteSettings();
  const [password, setPassword] = useState("");
  const err = remove.error;
  const fieldMessage = err && passwordCodes.has(err.code) ? errorMessage(t, err) : null;
  const formMessage = err && !fieldMessage ? errorMessage(t, err) : null;

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    if (remove.isPending || password === "") return;
    onStart();
    remove
      .mutateAsync(password)
      .then(() => {
        remove.reset();
        onDone();
      })
      .catch(() => {
        // Shown under the field or above the footer, from the mutation's error.
      });
  }

  return (
    <Dialog open onOpenChange={(o) => !o && !remove.isPending && onClose()}>
      <DialogContent closeLabel={t("dialog.close")}>
        <Form onSubmit={onSubmit}>
          <DialogHeader>
            <DialogTitle>{t("offsite.removeForm.title")}</DialogTitle>
          </DialogHeader>
          <WarningText>{t("offsite.removeForm.body")}</WarningText>
          <PasswordField
            id="offsite-remove-password"
            value={password}
            onChange={(v) => {
              setPassword(v);
              if (err) remove.reset();
            }}
            disabled={remove.isPending}
            error={fieldMessage}
          />
          {formMessage && <FieldError>{formMessage}</FieldError>}
          <DialogFooter>
            <Button type="submit" disabled={remove.isPending || password === ""}>
              {remove.isPending
                ? t("offsite.removeForm.submitting")
                : t("offsite.removeForm.submit")}
            </Button>
          </DialogFooter>
        </Form>
      </DialogContent>
    </Dialog>
  );
}
