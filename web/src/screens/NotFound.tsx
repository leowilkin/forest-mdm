import { useTitle } from "../session";
import { EmptyState, LinkButton } from "../ui/core";

export function NotFound({ what = "page" }: { what?: string }) {
  useTitle("Not found");
  return (
    <EmptyState icon="help" title={`This ${what} does not exist`} actions={<LinkButton to="/" variant="primary">Go to the overview</LinkButton>}>
      <p>It may have been deleted, or the address may be mistyped.</p>
    </EmptyState>
  );
}
