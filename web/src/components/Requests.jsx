import React, { useMemo, useState } from "react";

const tail = (value) => String(value || "").toLowerCase().split("_").at(-1);

export async function performRequestAction(action, setBusy, setError) {
  setBusy(true); setError("");
  try { await action(); return true; }
  catch (reason) { setError(reason?.message || String(reason)); return false; }
  finally { setBusy(false); }
}

export function ApprovalCard({ approval, disabled, onRespond }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const decisions = approval?.allowedDecisions || approval?.allowed_decisions || [];
  const label = (decision) => {
    const value = tail(decision);
    if (value === "session") return "本 Session 允许";
    if (value === "deny") return "拒绝";
    return "允许一次";
  };
  return <section className="request-card approval-card" aria-busy={busy}><div className="request-kicker">需要你的批准</div><h3>{approval?.title || "Codex 请求执行操作"}</h3>{approval?.explanation && <p>{approval.explanation}</p>}{approval?.command?.length > 0 && <pre>$ {approval.command.join(" ")}</pre>}{error && <div className="inline-error" role="alert">{error}</div>}<div className="request-actions">{decisions.map((decision) => <button key={decision} type="button" disabled={disabled || busy} className={tail(decision) === "deny" ? "secondary" : "primary"} onClick={() => performRequestAction(() => onRespond(decision), setBusy, setError)}>{busy ? "提交中…" : label(decision)}</button>)}</div></section>;
}

function Question({ question, value, onChange }) {
  const options = question.options || [];
  const multiple = question.allowsMultiple ?? question.allows_multiple;
  const free = question.allowsFreeForm ?? question.allows_free_form;
  const toggle = (id) => onChange({ ...value, selectedOptionIds: multiple ? value.selectedOptionIds.includes(id) ? value.selectedOptionIds.filter((current) => current !== id) : [...value.selectedOptionIds, id] : [id] });
  return <fieldset className="question"><legend><small>{question.header}</small>{question.prompt}</legend>{options.map((option) => <label className="option" key={option.optionId || option.option_id}><input type={multiple ? "checkbox" : "radio"} name={question.questionId || question.question_id} checked={value.selectedOptionIds.includes(option.optionId || option.option_id)} onChange={() => toggle(option.optionId || option.option_id)} /><span><strong>{option.label}</strong>{option.description && <small>{option.description}</small>}</span></label>)}{free && <textarea rows="2" placeholder="其他回答" value={value.freeFormText} onChange={(event) => onChange({ ...value, freeFormText: event.target.value })} />}</fieldset>;
}

export function UserInputCard({ request, disabled, onSubmit }) {
  const questions = request?.questions || [];
  const initial = useMemo(() => Object.fromEntries(questions.map((question) => [question.questionId || question.question_id, { selectedOptionIds: [], freeFormText: "" }])), [request]);
  const [answers, setAnswers] = useState(initial);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const submit = (event) => { event.preventDefault(); const result = questions.map((question) => ({ questionId: question.questionId || question.question_id, ...(answers[question.questionId || question.question_id] || {}) })); performRequestAction(() => onSubmit(result), setBusy, setError); };
  return <form className="request-card question-card" aria-busy={busy} onSubmit={submit}><div className="request-kicker">Codex 需要你的回答</div>{questions.map((question) => { const id = question.questionId || question.question_id; return <Question key={id} question={question} value={answers[id] || { selectedOptionIds: [], freeFormText: "" }} onChange={(value) => setAnswers((current) => ({ ...current, [id]: value }))} />; })}{error && <div className="inline-error" role="alert">{error}</div>}<div className="request-actions"><button className="primary" disabled={disabled || busy} type="submit">{busy ? "提交中…" : "提交回答"}</button></div></form>;
}

export function PendingRequests({ requests = [], disabled, onApproval, onUserInput }) {
  return <div className="pending-stack">{requests.map((pending, index) => {
    const approval = pending.approval;
    const userInput = pending.userInput || pending.user_input;
    if (approval) return <ApprovalCard approval={approval} disabled={disabled} onRespond={(decision) => onApproval(approval, decision)} key={approval.approvalId || approval.approval_id || index} />;
    if (userInput) return <UserInputCard request={userInput} disabled={disabled} onSubmit={(answers) => onUserInput(userInput, answers)} key={userInput.userInputRequestId || userInput.user_input_request_id || index} />;
    return null;
  })}</div>;
}
