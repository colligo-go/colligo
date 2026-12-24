------------------------------- MODULE resume -------------------------------
EXTENDS Naturals, Sequences

CONSTANTS GroupCount, MaxFailures, MaxRestarts, MaxAttempts, Disabled
CONSTANTS Empty, Torn, NotWritten, Pending

Groups == 1..GroupCount
Versions == {1, 2}
DeclaredVersion == 1
NoValidator == 0
Content(v, g) == <<v, g>>
Contents == {Empty, Torn} \cup (Versions \X Groups)
SourceContent(v) == [g \in Groups |-> Content(v, g)]
NoContent == [g \in Groups |-> Empty]

Statuses ==
  {"pending", "queued", "downloading", "verifying", "validating", "done",
   "failed", "retrying", "abandoned", "invalid", "stale", "superseded",
   "adopted"}

Transitions ==
  {<<"pending", "queued">>,
   <<"queued", "downloading">>,
   <<"downloading", "verifying">>,
   <<"downloading", "failed">>,
   <<"downloading", "superseded">>,
   <<"verifying", "validating">>,
   <<"verifying", "failed">>,
   <<"validating", "done">>,
   <<"validating", "invalid">>,
   <<"failed", "retrying">>,
   <<"retrying", "downloading">>,
   <<"failed", "abandoned">>,
   <<"abandoned", "retrying">>,
   <<"done", "stale">>,
   <<"stale", "verifying">>,
   <<"invalid", "verifying">>,
   <<"done", "superseded">>,
   <<"pending", "adopted">>,
   <<"adopted", "verifying">>,
   <<"adopted", "stale">>}

Names == {"none", "part", "final"}
Phases == {"down", "start", "reconcile", "transfer", "verify", "validate",
           "rename", "publish"}

VARIABLES source, cached, durable, nameCached, nameDurable, diary,
          diaryDurable, session, failures, restarts, unseenDamage, late

content == <<cached, durable>>
names == <<nameCached, nameDurable>>
diaries == <<diary, diaryDurable>>
budget == <<failures, restarts>>
aside == <<unseenDamage, late>>
vars == <<source, cached, durable, nameCached, nameDurable, diary,
          diaryDurable, session, failures, restarts, unseenDamage, late>>

On(defence) == Disabled # defence

NoneWritten == [g \in Groups |-> NotWritten]
AllPending == [g \in Groups |-> Pending]
Idle == [phase |-> "down", etag |-> NoValidator, cv |-> NoneWritten,
         synced |-> {}, dirSynced |-> FALSE]
AfterFailure == [session EXCEPT !.phase = "start", !.cv = NoneWritten, !.synced = {}]

Status(d) == IF d.events = <<>> THEN "pending" ELSE d.events[Len(d.events)][2]
Transition(d, to) == [d EXCEPT !.events = Append(@, <<Status(d), to>>)]
IsVerified(d, g) == d.groups[g] # Pending
WrittenInSession == {g \in Groups : session.cv[g] # NotWritten}
VerifiedPrefix(d) ==
  CHOOSE k \in 0..GroupCount :
    /\ \A g \in 1..k : IsVerified(d, g)
    /\ k < GroupCount => ~IsVerified(d, k + 1)
Progressed(d) == \E g \in WrittenInSession : g <= VerifiedPrefix(d)
PartContent == IF nameCached = "part" THEN cached ELSE NoContent
Surviving == IF nameDurable = "none" THEN NoContent ELSE durable

SafeGroups == IF session.dirSynced THEN session.synced ELSE {}

SafeOffset(d) ==
  [d EXCEPT !.groups = [g \in Groups |->
                          IF g \in SafeGroups /\ ~IsVerified(d, g)
                            THEN session.cv[g]
                            ELSE d.groups[g]],
            !.etag = session.etag]

Diaries ==
  [events : Seq(Statuses \X Statuses),
   groups : [Groups -> {Pending} \cup Contents],
   etag : {NoValidator} \cup Versions,
   attempts : 0..MaxAttempts]

TypeOK ==
  /\ source \in [version : Versions, declaresChecksum : BOOLEAN, contentValid : BOOLEAN]
  /\ cached \in [Groups -> Contents]
  /\ durable \in [Groups -> Contents]
  /\ nameCached \in Names
  /\ nameDurable \in Names
  /\ diary \in Diaries
  /\ diaryDurable \in Diaries
  /\ session \in [phase : Phases,
                  etag : {NoValidator} \cup Versions,
                  cv : [Groups -> {NotWritten} \cup Contents],
                  synced : SUBSET Groups,
                  dirSynced : BOOLEAN]
  /\ failures \in 0..MaxFailures
  /\ restarts \in 0..MaxRestarts
  /\ unseenDamage \subseteq Groups
  /\ late \subseteq (Versions \X Groups)

Init ==
  /\ source \in [version : {1}, declaresChecksum : BOOLEAN, contentValid : BOOLEAN]
  /\ cached = NoContent
  /\ durable = NoContent
  /\ nameCached = "none"
  /\ nameDurable = "none"
  /\ diary = [events |-> <<>>, groups |-> AllPending, etag |-> NoValidator,
              attempts |-> 0]
  /\ diaryDurable = diary
  /\ session = [Idle EXCEPT !.phase = "start"]
  /\ failures = 0
  /\ restarts = 0
  /\ unseenDamage = {}
  /\ late = {}

Commit(d) ==
  /\ diary' = d
  /\ UNCHANGED diaryDurable

CommitDurably(d) ==
  /\ diary' = d
  /\ diaryDurable' = d

CommitWithdrawal(d) ==
  IF On("DurableWithdrawal") THEN CommitDurably(d) ELSE Commit(d)

CommitApproval(d) ==
  IF On("DurableApprovalBeforeRename") THEN CommitDurably(d) ELSE Commit(d)

FailAttempt(d) ==
  LET failed == Transition(d, "failed")
  IN  IF On("ResetBudgetOnProgress") /\ Progressed(d)
        THEN [failed EXCEPT !.attempts = 0]
        ELSE failed

AtStart(statuses) ==
  /\ session.phase = "start"
  /\ Status(diary) \in statuses

Enqueue ==
  /\ AtStart({"pending"})
  /\ Commit(Transition(diary, "queued"))
  /\ UNCHANGED <<source, content, names, session, budget, aside>>

Begin ==
  /\ AtStart({"queued", "retrying"})
  /\ Commit(Transition(diary, "downloading"))
  /\ session' = [session EXCEPT !.phase = "reconcile"]
  /\ UNCHANGED <<source, content, names, budget, aside>>

ResumeDownload ==
  /\ AtStart({"downloading"})
  /\ session' = [session EXCEPT !.phase = "reconcile"]
  /\ UNCHANGED <<source, content, names, diaries, budget, aside>>

Retry ==
  /\ AtStart({"failed"})
  /\ diary.attempts < MaxAttempts
  /\ LET last == Len(diary.events)
         retried == IF On("AppendOnlyEvents")
                      THEN Transition(diary, "retrying")
                      ELSE [diary EXCEPT !.events[last] =
                                             <<diary.events[last][1], "retrying">>]
     IN  Commit([retried EXCEPT !.attempts = @ + 1])
  /\ UNCHANGED <<source, content, names, session, budget, aside>>

GiveUp ==
  /\ AtStart({"failed"})
  /\ diary.attempts = MaxAttempts
  /\ Commit(Transition(diary, "abandoned"))
  /\ session' = Idle
  /\ UNCHANGED <<source, content, names, budget, aside>>

Revive ==
  /\ AtStart({"abandoned"})
  /\ On("ReviveAbandoned")
  /\ Commit([Transition(diary, "retrying") EXCEPT !.attempts = 0])
  /\ UNCHANGED <<source, content, names, session, budget, aside>>

ResumeVerify ==
  /\ AtStart({"verifying"})
  /\ session' = [session EXCEPT !.phase = "verify"]
  /\ UNCHANGED <<source, content, names, diaries, budget, aside>>

ResumeValidate ==
  /\ AtStart({"validating"})
  /\ session' = [session EXCEPT !.phase = "validate"]
  /\ UNCHANGED <<source, content, names, diaries, budget, aside>>

Recheck ==
  /\ AtStart({"done"})
  /\ source.version # diary.etag
  /\ IF On("NeverOverwriteDone")
       THEN /\ Commit(Transition(diary, "superseded"))
            /\ UNCHANGED content
       ELSE /\ cached' = SourceContent(source.version)
            /\ durable' = SourceContent(source.version)
            /\ Commit([diary EXCEPT !.groups = SourceContent(source.version),
                                    !.etag = source.version])
  /\ UNCHANGED <<source, names, session, budget, aside>>

Exit ==
  /\ AtStart({"done", "superseded", "invalid"} \cup
              IF On("ReviveAbandoned") THEN {} ELSE {"abandoned"})
  /\ session' = Idle
  /\ UNCHANGED <<source, content, names, diaries, budget, aside>>

Trusted(g) ==
  IF On("ReconcileAgainstDisk")
    THEN IsVerified(diary, g) /\ PartContent[g] = diary.groups[g]
    ELSE IsVerified(diary, g)

SafePoint ==
  CHOOSE k \in 0..GroupCount :
    /\ \A g \in 1..k : Trusted(g)
    /\ k < GroupCount => ~Trusted(k + 1)

Reconcile ==
  /\ session.phase = "reconcile"
  /\ LET safe == SafePoint
         kept == [g \in Groups |-> IF g <= safe THEN diary.groups[g] ELSE Pending]
     IN  /\ IF kept = diary.groups
              THEN UNCHANGED diaries
              ELSE CommitWithdrawal([diary EXCEPT !.groups = kept])
         /\ cached' = [g \in Groups |-> IF g <= safe THEN cached[g] ELSE Empty]
  /\ session' = [session EXCEPT !.phase = "transfer"]
  /\ unseenDamage' = {}
  /\ UNCHANGED <<source, durable, names, budget, late>>

CreatePart ==
  /\ session.phase = "transfer"
  /\ nameCached = "none"
  /\ nameCached' = "part"
  /\ session' = [session EXCEPT !.dirSynced = FALSE]
  /\ UNCHANGED <<source, content, nameDurable, diaries, budget, aside>>

FsyncDirectory ==
  /\ session.phase \in {"transfer", "publish"}
  /\ nameCached # "none"
  /\ ~session.dirSynced
  /\ nameDurable' = nameCached
  /\ session' = [session EXCEPT !.dirSynced = TRUE]
  /\ UNCHANGED <<source, content, nameCached, diaries, budget, aside>>

Requestable(g) ==
  /\ session.phase = "transfer"
  /\ nameCached = "part"
  /\ ~IsVerified(diary, g)
  /\ session.cv[g] = NotWritten

ValidatorMatches == session.etag \in {NoValidator, source.version}
SourceSwapped == ~ValidatorMatches

StopConnections ==
  late' = IF On("StopEveryConnection")
            THEN {}
            ELSE {Content(source.version, g) : g \in {h \in Groups : Requestable(h)}}

Write(g, c) ==
  /\ cached' = [cached EXCEPT ![g] = c]
  /\ session' = [session EXCEPT !.cv[g] = c,
                                !.etag = IF @ = NoValidator THEN source.version ELSE @]

Receive206(g) ==
  /\ Requestable(g)
  /\ ValidatorMatches
  /\ Write(g, Content(source.version, g))
  /\ UNCHANGED <<source, durable, names, diaries, budget, aside>>

ReceiveStaleValidator(g) ==
  /\ Requestable(g)
  /\ SourceSwapped
  /\ source.declaresChecksum
  /\ Write(g, Content(source.version, g))
  /\ UNCHANGED <<source, durable, names, diaries, budget, aside>>

ReceiveNewValidator(g) ==
  /\ Requestable(g)
  /\ SourceSwapped
  /\ IF On("SupersedeOnNewValidator")
       THEN /\ Commit(Transition(SafeOffset(diary), "superseded"))
            /\ session' = AfterFailure
            /\ StopConnections
            /\ UNCHANGED cached
       ELSE /\ Write(g, Content(source.version, g))
            /\ UNCHANGED <<diaries, late>>
  /\ UNCHANGED <<source, durable, names, budget, unseenDamage>>

ReceiveRangeIgnored(g) ==
  /\ Requestable(g)
  /\ ValidatorMatches
  /\ IF On("RejectRangeIgnored")
       THEN /\ Commit([FailAttempt(SafeOffset(diary)) EXCEPT !.attempts = MaxAttempts])
            /\ session' = AfterFailure
            /\ StopConnections
            /\ UNCHANGED cached
       ELSE /\ Write(g, Content(source.version, 1))
            /\ UNCHANGED <<diaries, late>>
  /\ UNCHANGED <<source, durable, names, budget, unseenDamage>>

ReceiveNetworkError(g) ==
  /\ Requestable(g)
  /\ Commit(FailAttempt(SafeOffset(diary)))
  /\ session' = AfterFailure
  /\ StopConnections
  /\ UNCHANGED <<source, content, names, budget, unseenDamage>>

LateWrite ==
  \E c \in late :
    /\ cached' = [cached EXCEPT ![c[2]] = IF @ = c THEN @ ELSE Torn]
    /\ late' = late \ {c}
    /\ UNCHANGED <<source, durable, names, diaries, session, budget, unseenDamage>>

WriteFailsNoSpace(g) ==
  /\ Requestable(g)
  /\ ValidatorMatches
  /\ failures < MaxFailures
  /\ cached' = [cached EXCEPT ![g] = Torn]
  /\ IF On("SafeOffsetBeforeENOSPC")
       THEN Commit(SafeOffset(diary))
       ELSE UNCHANGED diaries
  /\ session' = Idle
  /\ failures' = failures + 1
  /\ UNCHANGED <<source, durable, names, restarts, aside>>

FsyncPart ==
  /\ session.phase = "transfer"
  /\ cached # durable \/ WrittenInSession # session.synced
  /\ durable' = cached
  /\ session' = [session EXCEPT !.synced = WrittenInSession]
  /\ UNCHANGED <<source, cached, names, diaries, budget, aside>>

FsyncFails ==
  /\ session.phase = "transfer"
  /\ cached # durable
  /\ failures < MaxFailures
  /\ \E reachedDisk \in [Groups -> BOOLEAN] :
       LET survivor == [g \in Groups |-> IF reachedDisk[g] THEN cached[g] ELSE durable[g]]
       IN  /\ cached' = survivor
           /\ durable' = survivor
  /\ IF On("AbortOnFsyncError")
       THEN /\ Commit(SafeOffset(diary))
            /\ session' = Idle
       ELSE UNCHANGED <<diaries, session>>
  /\ failures' = failures + 1
  /\ UNCHANGED <<source, names, restarts, aside>>

CommitGroup(g) ==
  /\ session.phase = "transfer"
  /\ session.cv[g] # NotWritten
  /\ ~IsVerified(diary, g)
  /\ On("FsyncBeforeVerified") => g \in session.synced
  /\ On("DirFsyncAfterCreate") => session.dirSynced
  /\ Commit([diary EXCEPT !.groups[g] = session.cv[g], !.etag = session.etag])
  /\ UNCHANGED <<source, content, names, session, budget, aside>>

StartVerifying ==
  /\ session.phase = "transfer"
  /\ IF On("VerifyingAfterAllVerified")
       THEN \A g \in Groups : IsVerified(diary, g)
       ELSE \A g \in Groups : IsVerified(diary, g) \/ g \in WrittenInSession
  /\ IF On("VerifyEvenWithoutChecksum") \/ source.declaresChecksum
       THEN /\ Commit(Transition(diary, "verifying"))
            /\ session' = [session EXCEPT !.phase = "verify"]
       ELSE /\ Commit(Transition(diary, "validating"))
            /\ session' = [session EXCEPT !.phase = "validate"]
  /\ UNCHANGED <<source, content, names, budget, aside>>

RootMatches(c, d) == \A g \in Groups : c[g] = d.groups[g]
ChecksumMatches(c, g) == source.declaresChecksum => c[g] = Content(DeclaredVersion, g)
AssertionsPass(c, d) ==
  /\ RootMatches(c, d)
  /\ \A g \in Groups : ChecksumMatches(c, g)
  /\ source.contentValid

Verify ==
  /\ session.phase = "verify"
  /\ IF /\ RootMatches(PartContent, diary)
        /\ \A g \in Groups : ChecksumMatches(PartContent, g)
       THEN /\ CommitApproval(Transition(diary, "validating"))
            /\ session' = [session EXCEPT !.phase = "validate"]
       ELSE /\ CommitWithdrawal([Transition(diary, "failed") EXCEPT !.groups = AllPending])
            /\ session' = AfterFailure
  /\ unseenDamage' = {}
  /\ UNCHANGED <<source, content, names, budget, late>>

Validate ==
  /\ session.phase = "validate"
  /\ \/ nameCached = "part"
     \/ nameCached = "final" /\ On("FinishRenamedFile")
  /\ IF RootMatches(cached, diary) /\ source.contentValid
       THEN /\ session' = [session EXCEPT !.phase = IF nameCached = "final"
                                                     THEN "publish"
                                                     ELSE "rename"]
            /\ UNCHANGED diaries
       ELSE /\ CommitWithdrawal(
                 [Transition(diary, "invalid") EXCEPT
                    !.groups = [g \in Groups |->
                                  IF cached[g] = diary.groups[g]
                                    THEN diary.groups[g]
                                    ELSE Pending]])
            /\ session' = [session EXCEPT !.phase = "start"]
  /\ unseenDamage' = {}
  /\ UNCHANGED <<source, content, names, budget, late>>

Rename ==
  /\ session.phase \in IF On("AssertionsBeforeRename")
                         THEN {"rename"}
                         ELSE {"validate", "rename"}
  /\ nameCached = "part"
  /\ nameCached' = "final"
  /\ session' = [session EXCEPT !.phase = "publish", !.dirSynced = FALSE]
  /\ UNCHANGED <<source, content, nameDurable, diaries, budget, aside>>

CommitDone ==
  /\ session.phase = "publish"
  /\ nameCached = "final"
  /\ On("DirFsyncBeforeDone") => session.dirSynced
  /\ Commit(Transition(diary, "done"))
  /\ session' = [session EXCEPT !.phase = "start"]
  /\ UNCHANGED <<source, content, names, budget, aside>>

SourceSwaps ==
  /\ source.version = 1
  /\ source' = [source EXCEPT !.version = 2]
  /\ UNCHANGED <<content, names, diaries, session, budget, aside>>

PowerLoss ==
  /\ failures < MaxFailures
  /\ \E reachedDisk \in [Groups -> BOOLEAN],
        directoryReachedDisk \in BOOLEAN,
        diaryReachedDisk \in BOOLEAN :
       LET name == IF directoryReachedDisk THEN nameCached ELSE nameDurable
           survivor == IF name = "none"
                         THEN NoContent
                         ELSE [g \in Groups |-> IF reachedDisk[g] THEN cached[g] ELSE durable[g]]
           diarySurvivor == IF diaryReachedDisk THEN diary ELSE diaryDurable
       IN  /\ nameCached' = name
           /\ nameDurable' = name
           /\ cached' = survivor
           /\ durable' = survivor
           /\ diary' = diarySurvivor
           /\ diaryDurable' = diarySurvivor
  /\ session' = Idle
  /\ late' = {}
  /\ failures' = failures + 1
  /\ UNCHANGED <<source, restarts, unseenDamage>>

ProcessKilled ==
  /\ session.phase # "down"
  /\ failures < MaxFailures
  /\ session' = Idle
  /\ late' = {}
  /\ failures' = failures + 1
  /\ UNCHANGED <<source, content, names, diaries, restarts, unseenDamage>>

PartDamaged(g) ==
  /\ session.phase = "down"
  /\ failures < MaxFailures
  /\ nameCached = "part"
  /\ nameDurable = "part"
  /\ IsVerified(diary, g) \/ IsVerified(diaryDurable, g)
  /\ cached' = [cached EXCEPT ![g] = Torn]
  /\ durable' = [durable EXCEPT ![g] = Torn]
  /\ unseenDamage' = unseenDamage \cup {g}
  /\ failures' = failures + 1
  /\ UNCHANGED <<source, names, diaries, session, restarts, late>>

Restart ==
  /\ session.phase = "down"
  /\ restarts < MaxRestarts
  /\ session' = [Idle EXCEPT !.phase = "start", !.etag = diary.etag]
  /\ restarts' = restarts + 1
  /\ UNCHANGED <<source, content, names, diaries, failures, aside>>

Finished == session.phase = "down" /\ restarts = MaxRestarts

Rest == Finished /\ UNCHANGED vars

Protocol ==
  \/ Enqueue \/ Begin \/ ResumeDownload \/ Retry \/ GiveUp \/ Revive
  \/ ResumeVerify \/ ResumeValidate \/ Recheck \/ Exit
  \/ Reconcile \/ CreatePart \/ FsyncDirectory
  \/ \E g \in Groups : Receive206(g) \/ CommitGroup(g)
  \/ FsyncPart
  \/ StartVerifying \/ Verify \/ Validate \/ Rename \/ CommitDone
  \/ Restart

Server ==
  \E g \in Groups :
    \/ ReceiveStaleValidator(g)
    \/ ReceiveNewValidator(g)
    \/ ReceiveRangeIgnored(g)
    \/ ReceiveNetworkError(g)

Crashes ==
  \/ PowerLoss
  \/ ProcessKilled
  \/ FsyncFails
  \/ \E g \in Groups : WriteFailsNoSpace(g)

Next ==
  \/ Protocol
  \/ Server
  \/ Crashes
  \/ \E g \in Groups : PartDamaged(g)
  \/ SourceSwaps
  \/ LateWrite
  \/ Rest

Spec == Init /\ [][Next]_vars

CooperativeSpec ==
  /\ Init
  /\ source.contentValid
  /\ [][Protocol \/ Crashes \/ Rest]_vars
  /\ WF_vars(Protocol)

ProgressingCut ==
  \E g \in Groups :
    /\ ReceiveNetworkError(g)
    /\ Progressed(SafeOffset(diary))

BoundedCut ==
  /\ failures < MaxFailures
  /\ \E g \in Groups :
       /\ Requestable(g)
       /\ Commit(FailAttempt(SafeOffset(diary)))
  /\ session' = AfterFailure
  /\ StopConnections
  /\ failures' = failures + 1
  /\ UNCHANGED <<source, content, names, restarts, unseenDamage>>

ProgressingSpec ==
  /\ Init
  /\ source.contentValid
  /\ [][Protocol \/ ProgressingCut \/ Rest]_vars
  /\ WF_vars(Protocol)

FailingSpec ==
  /\ Init
  /\ source.contentValid
  /\ [][Protocol \/ BoundedCut \/ Rest]_vars
  /\ WF_vars(Protocol)

ClaimsHold(d, c) ==
  \A g \in Groups \ unseenDamage : IsVerified(d, g) => c[g] = d.groups[g]

VerifiedGroupsMatchDisk ==
  /\ ClaimsHold(diary, cached)
  /\ ClaimsHold(diary, Surviving)
  /\ ClaimsHold(diaryDurable, Surviving)

StatusSustained(d) ==
  /\ Status(d) \in {"verifying", "validating", "done"} =>
       \A g \in Groups : IsVerified(d, g)
  /\ Status(d) \in {"validating", "done"} =>
       \A g \in Groups \ unseenDamage : ChecksumMatches(Surviving, g)
  /\ Status(d) = "done" => nameDurable = "final"

DiaryClaimsSustained == StatusSustained(diary) /\ StatusSustained(diaryDurable)

Approved == {"validating", "done", "superseded"}

FinalNameOnlyAfterAssertions ==
  /\ nameCached = "final" =>
       Status(diary) \in Approved /\ AssertionsPass(cached, diary)
  /\ nameDurable = "final" =>
       Status(diaryDurable) \in Approved /\ AssertionsPass(Surviving, diaryDurable)

IsSourceContent(c) ==
  \E v \in Versions :
    /\ c = SourceContent(v)
    /\ source.declaresChecksum => v = DeclaredVersion

FinalFileIsSourceContent ==
  /\ nameCached = "final" => IsSourceContent(cached)
  /\ nameDurable = "final" => IsSourceContent(Surviving)

IsPrefix(s, t) == Len(s) <= Len(t) /\ SubSeq(t, 1, Len(s)) = s

TransitionsFollowTable ==
  [][\A i \in (Len(diary.events) + 1)..Len(diary'.events) :
       /\ diary'.events[i] \in Transitions
       /\ diary'.events[i][1] = IF i = 1 THEN "pending" ELSE diary'.events[i - 1][2]]_diary

EventsOnlyAppended ==
  [][\/ IsPrefix(diary.events, diary'.events)
     \/ PowerLoss /\ IsPrefix(diary'.events, diary.events)]_diary

DoneFileNeverOverwritten ==
  [][nameDurable = "final" =>
       /\ nameCached' = "final"
       /\ nameDurable' = "final"
       /\ cached' = cached
       /\ durable' = durable]_<<cached, durable, nameCached, nameDurable>>

EventuallyDone == <>(Status(diary) = "done")

ProgressNeverAbandoned == Status(diary) # "abandoned"

SafeOffsetWrittenBeforeENOSPC ==
  [][\A g \in Groups :
       WriteFailsNoSpace(g) => \A s \in SafeGroups : IsVerified(diary', s)]_vars


ShortDiary == Len(diary.events) <= 13

=============================================================================
