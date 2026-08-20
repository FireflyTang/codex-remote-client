import { useSyncExternalStore } from "react";

export function useCodexRemote(controller) {
  return useSyncExternalStore(controller.subscribe, controller.getState, controller.getState);
}
