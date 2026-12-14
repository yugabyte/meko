import { useEffect, useRef, useState, type ClipboardEvent, type FormEvent } from 'react';
import type { DatapackPeople, DatapackRef, ShareContact, ShareGrant } from '../../shared/types';
import { SHARE_GRANTS } from '../../shared/types';
import { isProjectDatapack } from '../../shared/datapacks';
import { MAX_SHARE_EMAILS, flattenPastedEmails, parseEmails, spliceEmails } from '../../shared/emails';
import { ApiError, api, errorMessage } from '../api';
import { cx } from '../util';
import { Busy, Dialog, ErrorText } from './common';
import { ShareLink } from './ShareLink';
import { ShareReviewers } from './ShareReviewers';
import { ShareSuggestions } from './ShareSuggestions';

const GRANT_TEXT: Record<ShareGrant, { title: string; text: string }> = {
  viewer: { title: 'Viewer', text: 'Read only. They can attach it to a project but can’t open it as one.' },
  contributor: { title: 'Contributor', text: 'Runs sessions and adds their own memories.' },
  maintainer: { title: 'Maintainer', text: 'Can also promote memories to shared knowledge and invite others.' },
};

/**
 * Invite people to a datapack through Meko's share API: a project's dedicated datapack, which shares
 * the project, or one of the shared datapacks attached to it (from the project home's rows). Its
 * share link first (ShareLink.tsx), then, for the dedicated datapack only, the reviewers of the
 * project's open PRs (they need the dedicated datapack to open the project, not a shared one). The
 * Emails field takes a list; addresses the lists shown already have (as members or pending invites)
 * are left out. Under it, the people invited before are suggested.
 */
export function ShareDialog({
  projectId,
  projectName,
  datapack,
  focusSessionId = null,
  onClose,
}: {
  projectId: string;
  /** What the dialog shares, for its title: the project's name for its dedicated datapack, else the datapack's. */
  projectName: string;
  datapack: DatapackRef;
  /** The session the dialog was opened from: its PR's reviewers come first. */
  focusSessionId?: string | null;
  onClose: () => void;
}) {
  const [people, setPeople] = useState<DatapackPeople | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [email, setEmail] = useState('');
  const [grant, setGrant] = useState<ShareGrant>('contributor');
  const [error, setError] = useState<string | null>(null);
  const [sent, setSent] = useState<string | null>(null);
  /** Addresses in the list that already had access or an invite, so weren't sent. */
  const [skipped, setSkipped] = useState<string | null>(null);
  /** The change went through, but the lists couldn't be read again: the ones shown may be out of date. */
  const [stale, setStale] = useState<string | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  /** The people invited before, to suggest; null while loading, or when they can't be read (no suggestions then). */
  const [contacts, setContacts] = useState<ShareContact[] | null>(null);
  const emailInput = useRef<HTMLInputElement>(null);

  useEffect(() => {
    api
      .datapackPeople(datapack.id)
      .then(setPeople)
      .catch((e) => setLoadError(errorMessage(e)));
  }, [datapack.id]);

  useEffect(() => {
    let live = true;
    api
      .shareContacts()
      .then((c) => live && setContacts(c))
      .catch(() => {});
    return () => {
      live = false;
    };
  }, []);

  /** Runs one change and shows the lists it returns; null when it failed (the error is shown). */
  const run = async <T extends DatapackPeople>(key: string, fn: () => Promise<T>, done?: string): Promise<T | null> => {
    setBusy(key);
    setError(null);
    setSent(null);
    setSkipped(null);
    try {
      const next = await fn();
      if (next.refreshError) setStale(next.refreshError);
      else {
        setPeople(next);
        setStale(null);
      }
      if (done) setSent(done);
      return next;
    } catch (e) {
      setError(errorMessage(e));
      return null;
    } finally {
      setBusy(null);
    }
  };

  // From the lists shown: while they load, or when they couldn't be read, nothing is left out.
  const withAccess = new Set(
    [...(people?.members ?? []).map((m) => m.email), ...(people?.invites ?? []).map((i) => i.email)].map((a) => a.toLowerCase()),
  );
  const typedEmails = parseEmails(email).emails;
  /** How many the Invite button would send. */
  const toSend = typedEmails.filter((a) => !withAccess.has(a.toLowerCase())).length;
  /** Not suggested: with access, invited, or in the field already. */
  const notSuggested = new Set([...withAccess, ...typedEmails.map((a) => a.toLowerCase())]);

  /** A suggestion picked: the field takes its address, and typing carries on after it. */
  const pickSuggestion = (next: string) => {
    setEmail(next);
    const el = emailInput.current;
    if (!el) return;
    el.focus();
    requestAnimationFrame(() => el.setSelectionRange(next.length, next.length));
  };

  /**
   * Stops suggesting someone: gone from the row at once. If the server refuses, the list is read
   * again (not put back as it was, which could bring back someone another × removed meanwhile).
   */
  const forgetSuggestion = (to: string) => {
    setContacts((c) => c?.filter((x) => x.email !== to) ?? c);
    api.forgetShareContact(to).catch((e) => {
      if (e instanceof ApiError && e.status === 404) return;
      setError(`Couldn't stop suggesting ${to}: ${errorMessage(e)}`);
      api
        .shareContacts()
        .then(setContacts)
        .catch(() => {});
    });
  };

  const invite = (e: FormEvent) => {
    e.preventDefault();
    const typed = email;
    const { emails, invalid } = parseEmails(typed);
    setSent(null);
    setSkipped(null);
    if (invalid.length) {
      setError(`Not an email: ${invalid.join(', ')}. Fix or remove ${invalid.length === 1 ? 'it' : 'them'}, then press Invite.`);
      return;
    }
    if (!emails.length) {
      setError('Enter an email address.');
      return;
    }
    const have = emails.filter((a) => withAccess.has(a.toLowerCase()));
    const to = emails.filter((a) => !withAccess.has(a.toLowerCase()));
    if (to.length > MAX_SHARE_EMAILS) {
      setError(`Invite at most ${MAX_SHARE_EMAILS} people at a time. This list has ${to.length}.`);
      return;
    }
    const skippedText = have.length ? `Already has access or an invite: ${have.join(', ')}.` : null;
    // Only the addresses still to invite stay in the field (unless it was changed meanwhile).
    const keep = (rest: string[]) => setEmail((v) => (v === typed ? rest.join(', ') : v));
    if (!to.length) {
      setError(null);
      setSkipped(skippedText);
      keep([]);
      return;
    }
    void run('invite', () => api.shareDatapack(datapack.id, { emails: to, grant })).then((r) => {
      setSkipped(skippedText);
      if (!r) return;
      setSent(`Invited ${r.invited.join(', ')}. Meko emails them the invite.`);
      if (r.failed.length) setError(r.failed.map((f) => `Couldn't invite ${f.email}: ${f.error}`).join(' '));
      keep(r.failed.map((f) => f.email));
    });
  };

  /** A column or row pasted from a spreadsheet: its new lines and tabs become separators. */
  const pasteEmails = (e: ClipboardEvent<HTMLInputElement>) => {
    const text = e.clipboardData.getData('text');
    if (!/[\r\n\t]/.test(text)) return;
    e.preventDefault();
    const el = e.currentTarget;
    const start = el.selectionStart ?? el.value.length;
    const next = spliceEmails(el.value, start, el.selectionEnd ?? start, flattenPastedEmails(text));
    setEmail(next.value);
    requestAnimationFrame(() => el.setSelectionRange(next.caret, next.caret));
  };

  const shareReviewer = (login: string, to: string, g: ShareGrant) =>
    run(`reviewer-${login}`, () => api.shareDatapack(datapack.id, { email: to, grant: g, login }), `Invited ${to}. Meko emails them the invite.`).then(
      (r) => r !== null,
    );

  return (
    <Dialog title={`Share “${projectName}”`} onClose={onClose}>
      <form className="stack" onSubmit={invite}>
        <span className="mono small muted share-dp">{datapack.name}</span>
        <ShareLink datapackId={datapack.id} />
        {datapack.role === 'dedicated' && (
          <ShareReviewers projectId={projectId} focusSessionId={focusSessionId} people={people} onShare={shareReviewer} busy={busy !== null} />
        )}
        {!isProjectDatapack(datapack.name) && (
          <p className="hint">
            This datapack’s name doesn’t start with adlc/proj/, so Kode won’t offer it to them as a project. They can still
            attach it to one.
          </p>
        )}
        <label className="field">
          <span className="label">Emails</span>
          <input
            ref={emailInput}
            id="share-email"
            className="input"
            type="text"
            inputMode="email"
            autoComplete="off"
            spellCheck={false}
            placeholder="name@example.com, other@example.com"
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            onPaste={pasteEmails}
          />
          <span className="hint">Several at once: separate them with commas, semicolons or spaces.</span>
        </label>
        {/* Only once the lists are in: until then, people with access can't be left out. */}
        {contacts && people && (
          <ShareSuggestions value={email} contacts={contacts} exclude={notSuggested} onPick={pickSuggestion} onForget={forgetSuggestion} />
        )}
        <div className="field" role="radiogroup" aria-label="Access">
          <span className="label">Access</span>
          <div className="dp-list share-grants">
            {SHARE_GRANTS.map((g) => (
              <button
                type="button"
                key={g}
                role="radio"
                aria-checked={grant === g}
                className={cx('dp-row', grant === g && 'sel')}
                onClick={() => setGrant(g)}
              >
                <span className="radio" />
                <span className="share-grant-text">
                  <b>{GRANT_TEXT[g].title}.</b> {GRANT_TEXT[g].text}
                </span>
              </button>
            ))}
          </div>
        </div>
        <p className="hint">Their memories stay their own. Promoted knowledge and knowledge-base files are shared.</p>
        <div className="share-actions">
          {sent && <span className="ok-text">{sent}</span>}
          <button className="btn primary" type="submit" disabled={!email.trim() || busy !== null}>
            {busy === 'invite' ? <Busy label="Inviting" /> : toSend > 1 ? `Invite ${toSend}` : 'Invite'}
          </button>
        </div>
        {skipped && <p className="hint">{skipped}</p>}
        <ErrorText error={error} />
      </form>

      <div className="field">
        <span className="label">People</span>
        {loadError && <p className="error-text">{loadError}</p>}
        {!people && !loadError && <p className="muted"><Busy label="Loading" /></p>}
        {stale && <p className="hint">{stale} The list below may be out of date.</p>}
        {people && (
          <div className="share-people">
            {people.members.map((m) => (
              <div className="share-person" key={`m-${m.email}`}>
                <span className="share-who">
                  {m.name ? `${m.name} · ` : ''}
                  <span className="muted">{m.email}</span>
                </span>
                <span className={cx('tag', m.grant !== 'owner' && 'shared')}>{m.grant}</span>
              </div>
            ))}
            {people.invites.map((i) => (
              <div className="share-person" key={`i-${i.inviteId}`}>
                <span className="share-who">{i.email}</span>
                <span className="tag shared">invited · {i.grant}</span>
                <span className="share-person-btns">
                  <button
                    className="btn small"
                    disabled={busy !== null}
                    onClick={() => void run(`resend-${i.inviteId}`, () => api.resendDatapackInvite(datapack.id, i.inviteId), `Sent the invite to ${i.email} again.`)}
                  >
                    {busy === `resend-${i.inviteId}` ? <Busy label="Sending" /> : 'Resend'}
                  </button>
                  <button
                    className="btn small danger-outline"
                    disabled={busy !== null}
                    onClick={() => void run(`revoke-${i.inviteId}`, () => api.revokeDatapackInvite(datapack.id, i.inviteId))}
                  >
                    {busy === `revoke-${i.inviteId}` ? <Busy label="Revoking" /> : 'Revoke'}
                  </button>
                </span>
              </div>
            ))}
            {people.members.length === 0 && people.invites.length === 0 && <p className="muted">No one yet.</p>}
          </div>
        )}
        <span className="hint">Removing someone who has accepted is done in Meko.</span>
      </div>
    </Dialog>
  );
}
