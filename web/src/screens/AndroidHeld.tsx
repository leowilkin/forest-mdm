// Android devices Google lists for the enterprise that Forest did not enroll,
// because the link they used no longer works. An administrator settles each
// one: accept it into Forest, or remove it from the enterprise.
import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { api } from "../api/endpoints";
import type { Ok } from "../api/types";
import { arr } from "../api/types";
import { relativeTime } from "../lib/format";
import { ConfirmDialog } from "../ui/Dialog";
import { useToast } from "../ui/Toast";
import { Button, Card } from "../ui/core";

type Held = NonNullable<Ok<"android.status">["held_devices"]>[number];

// A work profile says how the device is managed, not whose it is: a company-owned
// phone can have one too, and removing that one can erase the whole phone.
function kindText(d: Held): string {
  if (d.mode === "DEVICE_OWNER") return "Fully managed";
  if (d.mode === "PROFILE_OWNER") {
    if (d.ownership === "PERSONALLY_OWNED") return "Personal device with a work profile";
    if (d.ownership === "COMPANY_OWNED") return "Company-owned device with a work profile";
    return "Work profile, owner not reported";
  }
  return d.mode ?? "";
}

export function AndroidHeld({ onChanged }: { onChanged: () => unknown }) {
  const toast = useToast();
  const status = useQuery({ queryKey: ["android", "status"], queryFn: api.androidStatus, refetchInterval: 30_000 });
  const [accepting, setAccepting] = useState<Held | null>(null);
  const [removing, setRemoving] = useState<Held | null>(null);
  // The server decides: only a device positively known to be a personally owned work
  // profile gets the lighter confirmation. Everything else is treated as an erase.
  const erases = removing ? removing.needs_erase !== false : true;
  const held = arr(status.data?.held_devices);
  if (held.length === 0) return null;

  const label = (d: Held) => d.name || d.serial || "this device";
  const done = async (message: string) => {
    await status.refetch();
    await onChanged();
    toast.ok(message);
  };

  return (
    <Card title={`Held devices (${held.length})`}>
      <p>
        These devices are in your Android Enterprise at Google, but Forest did not enroll them because the enrollment link they used no longer works. That happens after restoring Forest from an older backup, or when someone enrolls
        with a link after it was revoked. They have no Forest record and get no policy until you decide.
      </p>
      <ul className="held">
        {held.map((d) => (
          <li key={d.id}>
            <div>
              <p className="held__name">{label(d)}</p>
              <p className="muted">
                {[kindText(d), d.serial ? `serial ${d.serial}` : "", d.enrolled_at ? `enrolled at Google ${relativeTime(d.enrolled_at)}` : ""].filter(Boolean).join(", ")}
              </p>
              {d.reason ? <p className="muted">{d.reason}</p> : null}
            </div>
            <div className="row">
              <Button size="sm" onClick={() => setAccepting(d)}>
                Accept
              </Button>
              <Button size="sm" variant="danger" onClick={() => setRemoving(d)}>
                Remove
              </Button>
            </div>
          </li>
        ))}
      </ul>

      <ConfirmDialog
        open={accepting !== null}
        onClose={() => setAccepting(null)}
        title={`Accept ${accepting ? label(accepting) : ""} into Forest?`}
        confirmLabel="Accept device"
        onConfirm={async () => {
          if (!accepting) return;
          await api.androidAcceptHeld(accepting.id);
          await done(`${label(accepting)} is now in Forest`);
        }}
      >
        <p>Accept it only if you recognize it. It appears under Devices and starts getting the policies of its groups. It does not count against any enrollment link.</p>
      </ConfirmDialog>
      <ConfirmDialog
        open={removing !== null}
        onClose={() => setRemoving(null)}
        title={`Remove ${removing ? label(removing) : ""} from the enterprise?`}
        confirmLabel={erases ? "Remove and erase" : "Remove the work profile"}
        danger
        typeToConfirm={removing && erases ? label(removing) : undefined}
        typeLabel={removing ? `Type ${label(removing)} to confirm` : undefined}
        onConfirm={async () => {
          if (!removing) return;
          await api.androidRemoveHeld(removing.id, erases);
          await done(`Removed ${label(removing)}`);
        }}
      >
        {removing?.mode === "DEVICE_OWNER" ? (
          <p>
            <strong>{label(removing)}</strong> is fully managed, so removing it from the enterprise factory-resets it: everything on it is erased. This cannot be undone.
          </p>
        ) : removing && erases && removing.mode === "PROFILE_OWNER" && removing.ownership === "COMPANY_OWNED" ? (
          <p>
            <strong>{label(removing)}</strong> is company-owned with a work profile. Removing a company-owned device from the enterprise can factory-reset the whole device, not only the work profile. Treat this as erasing the device. This
            cannot be undone.
          </p>
        ) : removing && erases ? (
          <p>
            Google has not told Forest how <strong>{label(removing)}</strong> is managed or who owns it. If it is company-owned, removing it from the enterprise factory-resets it and everything on it is erased. Treat this as erasing the
            device. This cannot be undone.
          </p>
        ) : (
          <p>
            The work profile on <strong>{removing ? label(removing) : ""}</strong> and everything in it is deleted. Personal apps and data are not touched. This cannot be undone.
          </p>
        )}
      </ConfirmDialog>
    </Card>
  );
}
