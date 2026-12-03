import { useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { useLocation, useNavigate } from "react-router";
import { useAuthMethods, useInvitationLookup, useJoin, useMe } from "@/api/queries";
import type { ApiError } from "@/api/client";
import { errorMessage } from "@/api/errors";
import { AuthCard } from "@/components/AuthCard";
import { Field, Form } from "@/components/Form";
import { ErrorState, Loading } from "@/components/states";
import { BodyText, FieldError, FieldHint, MutedText, PageTitle } from "@/components/Text";
import { TextLink } from "@/components/TextLink";
import { routes } from "@/lib/routes";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";

// The invitee's page: an Invitation link is `/join#<token>`. The token is read
// from the fragment, which a browser never sends in a request or a Referer, and
// it stays there until the account exists (so a reload works): it is sent only
// in a POST body. The join signs the person in, and `replace` takes the link
// out of the history entry so Back does not carry it. Nothing here goes near
// /onboarding: an invited account never passes the gate (PRD S1).

// The lookup's and the join's way of saying the link is dead: the Invitation is
// gone, or the token is not one.
const deadLink = (err: ApiError | null) =>
  err !== null &&
  (err.code === "INVITATION_NO_LONGER_VALID" ||
    (err.code === "VALIDATION" && err.args.field === "token"));

const isNameError = (err: ApiError | null) =>
  err?.code === "VALIDATION" && err.args.field === "user_display_name";

export function JoinPage() {
  const { t, i18n } = useTranslation();
  const navigate = useNavigate();
  const location = useLocation();
  const token = location.hash.slice(1) || null;
  const me = useMe();
  const methods = useAuthMethods();
  const localOff = methods.data?.local === false;
  const join = useJoin();
  // Asked only when the page can offer the form: not signed in (D8), local
  // sign-in on, and a token to ask with.
  const lookup = useInvitationLookup(
    token,
    me.data === null && methods.data !== undefined && !localOff,
  );
  const [password, setPassword] = useState("");
  const [userDisplayName, setUserDisplayName] = useState("");
  const [nameEdited, setNameEdited] = useState(false);
  const [nameBlurred, setNameBlurred] = useState(false);
  const [nameChecked, setNameChecked] = useState(false);

  const nameBlank = userDisplayName.trim() === "";
  const joinError = join.error;

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    if (join.isPending) return;
    setNameChecked(true);
    if (nameBlank) return;
    join.mutate(
      {
        token: token!,
        user_display_name: userDisplayName,
        password,
        // The language the person is reading this in: the server stores it as
        // their locale, and falls back to en-GB for anything it does not know.
        ...(i18n.language ? { locale: i18n.language } : {}),
      },
      { onSuccess: () => void navigate(routes.home, { replace: true }) },
    );
  }

  function clearServerError() {
    if (join.error) join.reset();
  }

  let body;
  let showsForm = false;
  if (me.error || methods.error) {
    // Retry asks again for whichever one failed.
    body = (
      <ErrorState
        error={(me.error ?? methods.error)!}
        onRetry={() => void (me.error ? me.refetch() : methods.refetch())}
      />
    );
  } else if (me.isPending || methods.isPending) {
    body = <Loading />;
  } else if (join.isSuccess) {
    // The account exists and Home is a moment away: never "you already belong".
    body = <Loading />;
  } else if (me.data && !join.isPending) {
    body = (
      <>
        <MutedText role="status">{t("join.alreadyMember")}</MutedText>
        <TextLink to={routes.home}>{t("join.goHome")}</TextLink>
      </>
    );
  } else if (localOff) {
    body = (
      <>
        <MutedText role="status">{t("register.unavailable")}</MutedText>
        <TextLink to={routes.login}>{t("join.signIn")}</TextLink>
      </>
    );
  } else if (token === null || deadLink(lookup.error) || deadLink(joinError)) {
    body = (
      <>
        <MutedText role="status">{t("errors.INVITATION_NO_LONGER_VALID")}</MutedText>
        <TextLink to={routes.login}>{t("join.signIn")}</TextLink>
      </>
    );
  } else if (lookup.error) {
    body = <ErrorState error={lookup.error} onRetry={() => void lookup.refetch()} />;
  } else if (!lookup.data) {
    body = <Loading />;
  } else if (joinError?.code === "EMAIL_TAKEN") {
    body = (
      <>
        <MutedText role="status">
          {t("join.emailTaken", { email: lookup.data.invited_email })}
        </MutedText>
        <TextLink to={routes.login}>{t("join.signIn")}</TextLink>
      </>
    );
  } else {
    showsForm = true;
    const { household_display_name: household, inviter_user_display_name: inviter } = lookup.data;
    const passwordError = joinError?.code === "WEAK_PASSWORD" ? errorMessage(t, joinError) : null;
    const nameError = isNameError(joinError)
      ? errorMessage(t, joinError!)
      : nameBlank && (nameChecked || (nameEdited && nameBlurred))
        ? t("join.nameRequired")
        : null;
    const failed =
      joinError && !passwordError && !isNameError(joinError) ? errorMessage(t, joinError) : null;
    const pending = join.isPending;
    body = (
      <>
        <MutedText>{t("join.invitedBy", { inviter, household })}</MutedText>
        <Form onSubmit={onSubmit}>
          <Field>
            <Label htmlFor="email">{t("fields.email")}</Label>
            <Input
              id="email"
              type="email"
              autoComplete="username"
              readOnly
              value={lookup.data.invited_email}
            />
          </Field>
          <Field>
            <Label htmlFor="user-display-name">{t("fields.userDisplayNameRequired")}</Label>
            <Input
              id="user-display-name"
              autoComplete="name"
              required
              value={userDisplayName}
              onChange={(e) => {
                setUserDisplayName(e.target.value);
                setNameEdited(true);
                clearServerError();
              }}
              onBlur={() => nameEdited && setNameBlurred(true)}
              disabled={pending}
              aria-invalid={nameError ? true : undefined}
              aria-describedby={nameError ? "user-display-name-error" : undefined}
            />
            {nameError && <FieldError id="user-display-name-error">{nameError}</FieldError>}
          </Field>
          <Field>
            <Label htmlFor="password">{t("fields.password")}</Label>
            <Input
              id="password"
              type="password"
              autoComplete="new-password"
              required
              value={password}
              onChange={(e) => {
                setPassword(e.target.value);
                clearServerError();
              }}
              disabled={pending}
              aria-invalid={passwordError ? true : undefined}
              aria-describedby={passwordError ? "password-hint password-error" : "password-hint"}
            />
            <FieldHint id="password-hint">{t("register.passwordHint")}</FieldHint>
            {passwordError && <FieldError id="password-error">{passwordError}</FieldError>}
          </Field>
          <BodyText>{t("join.facts", { household })}</BodyText>
          {failed && <FieldError>{failed}</FieldError>}
          <Button type="submit" disabled={pending}>
            {pending ? t("join.submitting") : t("join.submit", { household })}
          </Button>
        </Form>
      </>
    );
  }

  const heading = showsForm
    ? t("join.heading", { household: lookup.data!.household_display_name })
    : t("join.title");

  return (
    <AuthCard>
      <PageTitle>{heading}</PageTitle>
      {body}
    </AuthCard>
  );
}
