// The list of policies: what each manages, who it reaches, and whether it is on.
import { Link } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../api/endpoints";
import type { Policy } from "../api/types";
import { arr } from "../api/types";
import { relativeTime } from "../lib/format";
import { settingLabel, usedSettings } from "../policy/settings";
import { useCan, useTitle } from "../session";
import { useToast } from "../ui/Toast";
import { Card, EmptyState, ErrorNote, LinkButton, Loading, PageHeader } from "../ui/core";
import { Switch } from "../ui/form";
import { useGroups } from "./shared";

/** "Passcode, Firewall and 3 more" */
export function summarize(policy: Pick<Policy, "spec">): string {
  const names = [...new Set(usedSettings(policy.spec as Record<string, unknown>).map((k) => (k.startsWith("restrictions.") ? "Restrictions" : k.startsWith("custom.") ? "Custom settings" : settingLabel(k))))];
  if (names.length === 0) return "Manages nothing yet";
  if (names.length <= 3) return names.join(", ");
  return `${names.slice(0, 3).join(", ")} and ${names.length - 3} more`;
}

export function PoliciesPage() {
  useTitle("Policies");
  const can = useCan();
  const qc = useQueryClient();
  const toast = useToast();
  const policies = useQuery({ queryKey: ["policies"], queryFn: api.policies });
  const groups = useGroups();
  const groupName = new Map((groups.data?.items ?? []).map((g) => [g.id, g.name]));
  const items = [...(policies.data?.items ?? [])].sort((a, b) => b.priority - a.priority || a.name.localeCompare(b.name));

  const toggle = async (p: Policy, enabled: boolean) => {
    try {
      await api.updatePolicy(p.id, { enabled });
      await qc.invalidateQueries({ queryKey: ["policies"] });
      toast.ok(enabled ? `${p.name} is on` : `${p.name} is off`);
    } catch (e) {
      toast.error(e);
    }
  };

  return (
    <>
      <PageHeader
        title="Policies"
        lead="A policy is a set of settings Forest keeps in place on the groups you assign it to."
        actions={
          can("admin") ? null : (
            <LinkButton to="/policies/new" variant="primary" icon="plus">
              New policy
            </LinkButton>
          )
        }
      />
      {policies.isPending ? <Loading label="Loading policies" /> : null}
      {policies.isError ? <ErrorNote error={policies.error} retry={() => void policies.refetch()} /> : null}
      {policies.data && items.length === 0 ? (
        <EmptyState
          icon="shield"
          title="No policies yet"
          actions={
            can("admin") ? null : (
              <LinkButton to="/policies/new" variant="primary">
                Create a policy
              </LinkButton>
            )
          }
        >
          <p>Start with the basics most organizations want: require a passcode, turn on disk encryption and lock the screen when idle. Each setting shows which platforms can enforce it.</p>
          {can("admin") ? <p className="muted">Only administrators can create policies.</p> : null}
        </EmptyState>
      ) : null}
      {items.length > 0 ? (
        <Card flush>
          <div className="tablewrap">
            <table className="table">
              <caption className="sr-only">Policies</caption>
              <thead>
                <tr>
                  <th scope="col">Name</th>
                  <th scope="col" className="col-md">
                    Applies to
                  </th>
                  <th scope="col" className="col-lg">
                    Priority
                  </th>
                  <th scope="col" className="col-lg">
                    Changed
                  </th>
                  <th scope="col">On</th>
                </tr>
              </thead>
              <tbody>
                {items.map((p) => {
                  const gs = arr(p.group_ids);
                  return (
                    <tr key={p.id}>
                      <td>
                        <Link className="table__main" to={`/policies/${p.id}`}>
                          {p.name}
                        </Link>
                        <div className="table__sub">{summarize(p)}</div>
                      </td>
                      <td className="col-md">{gs.length === 0 ? <span className="muted">No group yet</span> : gs.map((g) => groupName.get(g) ?? "A deleted group").join(", ")}</td>
                      <td className="col-lg">{p.priority}</td>
                      <td className="col-lg">{relativeTime(p.updated_at)}</td>
                      <td>
                        <Switch checked={p.enabled} disabled={Boolean(can("admin"))} onChange={(v) => void toggle(p, v)} label={`${p.name} is turned on`} hideLabel />
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </Card>
      ) : null}
      {items.length > 1 ? <p className="muted pagefoot">When two policies set the same thing on one device, the one with the higher priority wins.</p> : null}
    </>
  );
}
