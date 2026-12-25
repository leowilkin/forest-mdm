// Development only (never part of a production build): every guide block and
// field type, rendered by the real renderer. Open /dev/guide while running
// `pnpm dev` to see how a channel's guide will look.
import { useState } from "react";
import { fixtureGuide, fixtureGuideDone, fixtureMethods } from "../guide/fixture";
import { GuideProgress, GuideView } from "../guide/GuideView";
import { Card, PageHeader } from "../ui/core";
import { Segmented } from "../ui/form";
import { MethodList } from "./EnrollPage";

export default function DevGuide() {
  const [which, setWhich] = useState<"progress" | "done" | "methods">("progress");
  const guide = which === "done" ? fixtureGuideDone : fixtureGuide;
  return (
    <div className="setup">
      <PageHeader title="Guide block preview" lead="Fixture data rendered by the same components that draw real guides. Forms here post to endpoints that do not exist, so submitting shows the error state." />
      <Segmented
        legend="Fixture"
        value={which}
        onChange={setWhich}
        options={[
          { value: "progress", label: "Guide in progress" },
          { value: "done", label: "Guide finished" },
          { value: "methods", label: "Enrollment methods" },
        ]}
      />
      {which === "methods" ? (
        <Card>
          <MethodList methods={fixtureMethods} />
        </Card>
      ) : (
        <Card className="setup__guide">
          <div className="setup__guidehead">
            <div>
              <h2>{guide.title}</h2>
              <p className="muted">{guide.summary}</p>
            </div>
            <GuideProgress guide={guide} />
          </div>
          <GuideView key={guide.id} guide={guide} />
        </Card>
      )}
    </div>
  );
}
