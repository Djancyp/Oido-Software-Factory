const taskActionsSelector = "[data-task-card-actions]";

export function shouldOpenTaskCard(target: { closest(selector: string): unknown }): boolean {
  return !target.closest(taskActionsSelector);
}
