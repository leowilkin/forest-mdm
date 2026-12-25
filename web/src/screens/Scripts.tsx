// Saved scripts: written once by an administrator, run by operators.
import { useEffect, useState } from "react";
import type { FormEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { fieldsOf } from "../api/client";
import { api } from "../api/endpoints";
import type { BulkResult, Platform, Script } from "../api/types";
import { arr } from "../api/types";
import { plural, relativeTime } from "../lib/format";
import { PLATFORMS, platformLabel, platformList } from "../lib/platform";
import { useCan, useTitle } from "../session";
import { ConfirmDialog, Dialog } from "../ui/Dialog";
import { useToast } from "../ui/Toast";
import { Button, Card, EmptyState, ErrorNote, Loading, Note, PageHeader } from "../ui/core";
import { CheckGroup, SelectField, TextArea, TextField } from "../ui/form";
import { DevicePicker } from "./shared";

const AGENT_PLATFORMS: Platform[] = ["macos", "windows", "linux"];
const INTERPRETERS = [
  { value: "", label: "Default for the platform" },
  { value: "sh", label: "sh" },
  { value: "bash", label: "bash" },
  { value: "zsh", label: "zsh" },
  { value: "powershell", label: "PowerShell" },
  { value: "python", label: "Python" },
];

function ScriptDialog({ open, onClose, script }: { open: boolean; onClose: () => void; script?: Script }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [platforms, setPlatforms] = useState<Platform[]>([]);
  const [interpreter, setInterpreter] = useState("");
  const [content, setContent] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);

  useEffect(() => {
    if (open) {
      setName(script?.name ?? "");
      setDescription(script?.description ?? "");
      setPlatforms(arr(script?.platforms) as Platform[]);
      setInterpreter(script?.interpreter ?? "");
      setContent(script?.content ?? "");
      setError(null);
    }
  }, [open, script]);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      const body = { name: name.trim(), description: description.trim(), platforms, interpreter, content };
      if (script) await api.updateScript(script.id, body);
      else await api.createScript(body);
      await qc.invalidateQueries({ queryKey: ["scripts"] });
      toast.ok(script ? "Saved" : `Saved ${body.name}`);
      onClose();
    } catch (err) {
      setError(err);
    } finally {
      setBusy(false);
    }
  };
  const fe = fieldsOf(error);

  return (
    <Dialog
      open={open}
      onClose={onClose}
      size="lg"
      title={script ? `Edit ${script.name}` : "New script"}
      onSubmit={(e) => void submit(e)}
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button type="submit" variant="primary" busy={busy}>
            Save script
          </Button>
        </>
      }
    >
      <TextField label="Name" value={name} onChange={(e) => setName(e.target.value)} error={fe.name} required autoFocus placeholder="Free up disk space" />
      <TextField label="What it does" optional value={description} onChange={(e) => setDescription(e.target.value)} error={fe.description} help="Operators read this before they run it." />
      <TextArea label="Script" mono rows={10} value={content} onChange={(e) => setContent(e.target.value)} error={fe.content} required />
      <div className="formgrid formgrid--2">
        <SelectField label="Interpreter" value={interpreter} onChange={(e) => setInterpreter(e.target.value)} options={INTERPRETERS} error={fe.interpreter} help="The default is sh on macOS and Linux, PowerShell on Windows." />
        <CheckGroup legend="Meant for" help="Leave all unticked if it works anywhere." values={platforms} onChange={setPlatforms} options={AGENT_PLATFORMS.map((p) => ({ value: p, label: platformLabel(p) }))} />
      </div>
      <Note tone="warning">
        <p>Scripts run with administrator rights on the device. Operators can run a saved script but cannot change it.</p>
      </Note>
      {error && Object.keys(fe).length === 0 ? <ErrorNote error={error} /> : null}
    </Dialog>
  );
}

export function ScriptsPage() {
  useTitle("Scripts");
  const can = useCan();
  const qc = useQueryClient();
  const toast = useToast();
  const viewer = can("operator");
  const scripts = useQuery({ queryKey: ["scripts"], queryFn: api.scripts, enabled: !viewer });
  const [editing, setEditing] = useState<Script | "new" | null>(null);
  const [running, setRunning] = useState<Script | null>(null);
  const [deleting, setDeleting] = useState<Script | null>(null);
  const [skipped, setSkipped] = useState<BulkResult | null>(null);
  const items = scripts.data?.items ?? [];

  return (
    <>
      <PageHeader
        title="Scripts"
        lead="Keep the scripts you trust here, then run them on one device or many."
        actions={
          <Button variant="primary" icon="plus" blocked={can("admin")} onClick={() => setEditing("new")}>
            New script
          </Button>
        }
      />
      {viewer ? (
        <Note tone="info">
          <p>Scripts run with administrator rights on devices, so viewers cannot read or run them. Operators and administrators can.</p>
        </Note>
      ) : scripts.isPending ? (
        <Loading label="Loading scripts" />
      ) : scripts.isError ? (
        <ErrorNote error={scripts.error} retry={() => void scripts.refetch()} />
      ) : items.length === 0 ? (
        <EmptyState
          icon="terminal"
          title="No saved scripts yet"
          actions={
            <Button variant="primary" blocked={can("admin")} onClick={() => setEditing("new")}>
              Write the first one
            </Button>
          }
        >
          <p>Save a script once, for example to clear a cache or collect logs, and anyone with the operator role can run it without writing shell themselves.</p>
        </EmptyState>
      ) : (
        <div className="stack">
          {items.map((s) => (
            <Card
              key={s.id}
              title={s.name}
              actions={
                <span className="row">
                  <Button size="sm" variant="primary" icon="terminal" onClick={() => setRunning(s)}>
                    Run
                  </Button>
                  <Button size="sm" icon="edit" blocked={can("admin")} onClick={() => setEditing(s)}>
                    Edit
                  </Button>
                  <Button size="sm" icon="trash" blocked={can("admin")} onClick={() => setDeleting(s)}>
                    Delete
                  </Button>
                </span>
              }
            >
              {s.description ? <p>{s.description}</p> : null}
              <p className="muted">
                {arr(s.platforms).length ? `For ${platformList(arr(s.platforms))}` : "For any platform the Forest agent runs on"}
                {s.interpreter ? `, runs with ${s.interpreter}` : ""}. Changed {relativeTime(s.updated_at)}.
              </p>
              <pre className="output output--short" tabIndex={0} aria-label={`Content of ${s.name}`}>
                {s.content}
              </pre>
            </Card>
          ))}
        </div>
      )}

      <ScriptDialog open={editing !== null} onClose={() => setEditing(null)} script={editing && editing !== "new" ? editing : undefined} />
      <DevicePicker
        open={running !== null}
        onClose={() => setRunning(null)}
        title={`Run ${running?.name ?? "script"} on`}
        confirmLabel="Run script"
        platforms={arr(running?.platforms).length ? arr(running?.platforms) : PLATFORMS}
        onConfirm={async (ids) => {
          if (!running) return;
          const r = await api.runScript(running.id, { device_ids: ids });
          await qc.invalidateQueries({ queryKey: ["commands"] });
          const n = arr(r.queued).length;
          if (Object.keys(r.skipped ?? {}).length > 0) setSkipped(r as BulkResult);
          else toast.ok(`${running.name}: sent to ${plural(n, "device")}. Results appear under Commands.`);
        }}
      />
      <Dialog open={skipped !== null} onClose={() => setSkipped(null)} title="Some devices were skipped" size="sm" footer={<Button variant="primary" onClick={() => setSkipped(null)}>Done</Button>}>
        <p>
          Sent to {plural(arr(skipped?.queued).length, "device")}. {plural(Object.keys(skipped?.skipped ?? {}).length, "device")} could not take it:
        </p>
        <ul className="bullets">
          {[...new Set(Object.values(skipped?.skipped ?? {}))].map((why) => (
            <li key={why}>{why}</li>
          ))}
        </ul>
      </Dialog>
      <ConfirmDialog
        open={deleting !== null}
        onClose={() => setDeleting(null)}
        title={`Delete the script ${deleting?.name ?? ""}?`}
        confirmLabel="Delete script"
        danger
        onConfirm={async () => {
          if (!deleting) return;
          await api.deleteScript(deleting.id);
          await qc.invalidateQueries({ queryKey: ["scripts"] });
          toast.ok("Script deleted");
        }}
      >
        <p>Nobody can run it from here any more. Results of earlier runs stay under Commands.</p>
      </ConfirmDialog>
    </>
  );
}
