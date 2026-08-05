import { useState } from "react";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
  DialogFooter,
} from "@/components/ui/dialog";

export type PromptDialogRequest = {
  title: string;
  description?: string;
  required?: boolean;
  submitLabel?: string;
  onSubmit: (value: string) => void | Promise<void>;
};

/**
 * One shared note/reason dialog for every admin action that used to reach
 * for window.prompt() (acknowledge alert, revoke SEBI registration, reject
 * KYC) -- a native prompt looks out of place next to the rest of the UI and
 * can't be styled or made to require a non-empty answer client-side. Mount
 * ONE <PromptDialog> at the admin page's top level with this hook's state;
 * pass `open` down to whichever tabs need to trigger it, so there's only
 * ever one prompt on screen at a time regardless of which tab asked for it.
 */
export function usePromptDialog() {
  const [request, setRequest] = useState<PromptDialogRequest | null>(null);
  const [value, setValue] = useState("");

  function open(req: PromptDialogRequest) {
    setValue("");
    setRequest(req);
  }
  function close() {
    setRequest(null);
    setValue("");
  }
  async function submit() {
    if (!request) return;
    if (request.required && !value.trim()) return;
    const { onSubmit } = request;
    const v = value;
    close();
    await onSubmit(v);
  }

  return { request, value, setValue, open, close, submit };
}

export type PromptDialogState = ReturnType<typeof usePromptDialog>;
export type OpenPromptDialog = PromptDialogState["open"];

export function PromptDialog({ state }: { state: PromptDialogState }) {
  const { request, value, setValue, close, submit } = state;
  return (
    <Dialog open={!!request} onOpenChange={(open) => !open && close()}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{request?.title}</DialogTitle>
          {request?.description && <DialogDescription>{request.description}</DialogDescription>}
        </DialogHeader>
        <Textarea
          value={value}
          onChange={(e) => setValue(e.target.value)}
          placeholder="Note…"
          autoFocus
          onKeyDown={(e) => {
            if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) submit();
          }}
        />
        <DialogFooter>
          <Button variant="outline" onClick={close}>
            Cancel
          </Button>
          <Button onClick={submit} disabled={!!request?.required && !value.trim()}>
            {request?.submitLabel ?? "Submit"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
