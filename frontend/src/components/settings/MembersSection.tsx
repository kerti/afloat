import { useEffect, useRef, useState, type FormEvent, type RefObject } from "react";
import { useTranslation } from "react-i18next";
import { useQueryClient } from "@tanstack/react-query";
import type { ApiError } from "@/api/client";
import {
  useCreateInvitation,
  useInvitations,
  useRevokeInvitation,
  useUsers,
  usersKey,
} from "@/api/queries";
import { errorMessage } from "@/api/errors";
import { Field, Form, Section } from "@/components/Form";
import { ListCard, StaticRow } from "@/components/List";
import { NoticeCard } from "@/components/NoticeCard";
import { ErrorState, Loading } from "@/components/states";
import { BodyText, EmptyState, FieldError, MutedText } from "@/components/Text";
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
import { toastError, toastPlain } from "@/lib/plainToast";
import { routes } from "@/lib/routes";
import { useDialogParam } from "@/lib/useDialogParam";

// The one-time link and the address it is for. Component state only: it is
// never stored, so it is gone when dismissed, on leaving Settings and on refresh.
type Link = { id: string; url: string; email: string };

function InviteForm({ close, onCreated }: { close: () => void; onCreated: (l: Link) => void }) {
  const { t } = useTranslation();
  // No client id: the server mints it, and a create is not replay-safe, so a
  // retry is a fresh create (ui-conventions, Forms).
  const create = useCreateInvitation();
  const [email, setEmail] = useState("");
  const [edited, setEdited] = useState(false);
  const [touched, setTouched] = useState(false);
  const [submitted, setSubmitted] = useState(false);

  const pending = create.isPending;
  const blank = email.trim() === "";
  const err = create.error;
  const fieldErr =
    err !== null &&
    (err.code === "EMAIL_TAKEN" ||
      (err.code === "VALIDATION" && err.args.field === "invited_email"));
  const fieldMessage = fieldErr
    ? err.code === "EMAIL_TAKEN"
      ? t("members.emailTaken")
      : errorMessage(t, err)
    : (touched || submitted) && blank
      ? t("members.emailRequired")
      : null;
  const formMessage = err && !fieldErr ? errorMessage(t, err) : null;

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    if (pending) return;
    setSubmitted(true);
    if (blank) return;
    create
      .mutateAsync({ invited_email: email })
      .then((created) => {
        // The token is read here and nowhere else; the link is composed from the
        // route, with the token in the fragment only.
        onCreated({
          id: created.invitation.id,
          url: `${window.location.origin}${routes.join}#${created.token}`,
          email: created.invitation.invited_email,
        });
        toastPlain(t("members.created"));
        close();
      })
      .catch(() => {});
  }

  return (
    <Form onSubmit={onSubmit}>
      <DialogHeader>
        <DialogTitle>{t("members.inviteHeading")}</DialogTitle>
      </DialogHeader>
      <Field>
        <Label htmlFor="invited-email">{t("fields.invitedEmail")}</Label>
        <Input
          id="invited-email"
          type="email"
          autoComplete="off"
          value={email}
          disabled={pending}
          onChange={(e) => {
            setEmail(e.target.value);
            setEdited(true);
            if (err) create.reset();
          }}
          onBlur={() => edited && setTouched(true)}
          aria-invalid={fieldMessage ? true : undefined}
          aria-describedby={fieldMessage ? "invited-email-error" : undefined}
        />
        {fieldMessage && <FieldError id="invited-email-error">{fieldMessage}</FieldError>}
      </Field>
      {formMessage && <FieldError>{formMessage}</FieldError>}
      <DialogFooter>
        <Button type="button" variant="outline" disabled={pending} onClick={close}>
          {t("members.cancel")}
        </Button>
        <Button type="submit" disabled={pending}>
          {pending ? t("members.submitting") : t("members.submit")}
        </Button>
      </DialogFooter>
    </Form>
  );
}

function LinkCard({
  link,
  copyRef,
  onDismiss,
}: {
  link: Link;
  copyRef: RefObject<HTMLButtonElement | null>;
  onDismiss: () => void;
}) {
  const { t } = useTranslation();
  const [copied, setCopied] = useState(false);
  // The selectable field is the fallback when the clipboard is not offered.
  function copy() {
    navigator.clipboard
      ?.writeText(link.url)
      .then(() => setCopied(true))
      .catch(() => {});
  }

  return (
    <NoticeCard dismissLabel={t("members.dismiss")} onDismiss={onDismiss}>
      <BodyText>{t("members.linkFor", { email: link.email })}</BodyText>
      <div className="flex gap-2">
        <Input
          readOnly
          value={link.url}
          aria-label={t("members.linkLabel")}
          onFocus={(e) => e.currentTarget.select()}
        />
        <Button ref={copyRef} type="button" variant="outline" onClick={copy}>
          {copied ? t("members.copied") : t("members.copy")}
        </Button>
      </div>
      <MutedText>{t("members.linkNote")}</MutedText>
    </NoticeCard>
  );
}

export function MembersSection({ meId }: { meId: string }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const users = useUsers();
  const invitations = useInvitations();
  const revoke = useRevokeInvitation();
  const newParam = useDialogParam("new");
  const [link, setLink] = useState<Link | null>(null);
  // Set by a create: the card takes focus once the dialog has closed (closing
  // goes back in history, so it can outlive the card's first render), and the
  // dialog does not hand focus back to the Invite button meanwhile.
  const cardTakesFocus = useRef(false);
  const copyRef = useRef<HTMLButtonElement>(null);
  const dialogOpen = newParam.value === "invitation";
  useEffect(() => {
    if (!cardTakesFocus.current || dialogOpen || !link) return;
    // After the dialog's own teardown has finished with focus.
    const id = setTimeout(() => {
      copyRef.current?.focus();
      cardTakesFocus.current = false;
    }, 0);
    return () => clearTimeout(id);
  }, [dialogOpen, link]);

  // Immediate, no confirm and no Undo: a revoked link cannot come back, and a
  // slip costs one new invitation. A 404 means it is already gone (revoked
  // elsewhere, or joined), so both lists are refetched and nothing is raised.
  function onRevoke(id: string, email: string) {
    if (revoke.isPending) return;
    revoke
      .mutateAsync(id)
      .then(() => {
        setLink((l) => (l?.id === id ? null : l));
        toastPlain(t("members.revoked", { email }));
      })
      .catch((e: ApiError) => {
        if (e.code === "NOT_FOUND") {
          setLink((l) => (l?.id === id ? null : l));
          void qc.invalidateQueries({ queryKey: usersKey });
        } else toastError(errorMessage(t, e));
      });
  }

  const failed = users.error ?? invitations.error;
  // The card goes with its invitation: revoked here, or no longer pending
  // (someone joined). Until the list is known it stays.
  const shownLink =
    link && (!invitations.data || invitations.data.items.some((i) => i.id === link.id))
      ? link
      : null;
  return (
    <Section id="members" labelledBy="members-heading">
      {shownLink && (
        <LinkCard
          key={shownLink.id}
          link={shownLink}
          copyRef={copyRef}
          onDismiss={() => setLink(null)}
        />
      )}
      {failed ? (
        <ErrorState
          error={failed}
          onRetry={() => {
            void users.refetch();
            void invitations.refetch();
          }}
        />
      ) : !users.data || !invitations.data ? (
        <Loading />
      ) : (
        <>
          <ListCard label={t("members.title")}>
            {users.data.items.map((u) => (
              <StaticRow key={u.id} note={u.id === meId ? t("members.you") : undefined}>
                {u.user_display_name}
              </StaticRow>
            ))}
          </ListCard>
          <Section subsection id="pending-invitations" title={t("members.pendingHeading")}>
            {invitations.data.items.length === 0 ? (
              <EmptyState>{t("members.noPending")}</EmptyState>
            ) : (
              <ListCard label={t("members.pendingHeading")}>
                {invitations.data.items.map((i) => (
                  <StaticRow
                    key={i.id}
                    action={
                      <Button
                        type="button"
                        variant="ghost"
                        disabled={revoke.isPending}
                        aria-label={t("members.revokeFor", { email: i.invited_email })}
                        onClick={() => onRevoke(i.id, i.invited_email)}
                      >
                        {t("members.revoke")}
                      </Button>
                    }
                  >
                    {i.invited_email}
                  </StaticRow>
                ))}
              </ListCard>
            )}
          </Section>
          <Button className="w-full" onClick={() => newParam.open("invitation")}>
            {t("members.invite")}
          </Button>
        </>
      )}
      {newParam.value === "invitation" && (
        <Dialog open onOpenChange={(o) => !o && newParam.close()}>
          <DialogContent
            closeLabel={t("dialog.close")}
            onCloseAutoFocus={(e) => {
              if (cardTakesFocus.current) e.preventDefault();
              cardTakesFocus.current = false;
            }}
          >
            <InviteForm
              close={newParam.close}
              onCreated={(l) => {
                cardTakesFocus.current = true;
                setLink(l);
              }}
            />
          </DialogContent>
        </Dialog>
      )}
    </Section>
  );
}
