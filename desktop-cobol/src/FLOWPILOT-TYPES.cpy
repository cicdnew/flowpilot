      *> Shared zero-GC fixed-width binary/character tables for FlowPilot COBOL Engine
       01  WS-PROXY-STORE EXTERNAL.
           05  WS-PROXY-COUNT       PIC S9(9) COMP-5.
           05  WS-PROXY-CURSOR      PIC S9(9) COMP-5.
           05  WS-PROXY-ROW OCCURS 512 TIMES.
               10  P-ID             PIC X(48).
               10  P-SERVER         PIC X(128).
               10  P-PROTO          PIC X(16).
               10  P-USER           PIC X(64).
               10  P-PASS           PIC X(64).
               10  P-GEO            PIC X(16).
               10  P-STATUS         PIC X(16).
               10  P-LEASED         PIC S9(9) COMP-5.
               10  P-USED-CNT       PIC S9(9) COMP-5.

       01  WS-TASK-STORE EXTERNAL.
           05  WS-TASK-COUNT        PIC S9(9) COMP-5.
           05  WS-M-ENQUEUED        PIC S9(9) COMP-5.
           05  WS-M-RUNNING         PIC S9(9) COMP-5.
           05  WS-M-COMPLETED       PIC S9(9) COMP-5.
           05  WS-M-FAILED          PIC S9(9) COMP-5.
           05  WS-TASK-ROW OCCURS 2048 TIMES.
               10  T-ID             PIC X(48).
               10  T-NAME           PIC X(64).
               10  T-URL            PIC X(256).
               10  T-WAIT-SEL       PIC X(64).
               10  T-EXTRACT-SEL    PIC X(64).
               10  T-PRIORITY       PIC S9(9) COMP-5.
               10  T-STATUS         PIC S9(9) COMP-5.
               10  T-PROXY-IDX      PIC S9(9) COMP-5.
               10  T-PID            PIC S9(9) COMP-5.
               10  T-LAUNCH-MS      PIC S9(9) COMP-5.
               10  T-TOTAL-MS       PIC S9(9) COMP-5.
               10  T-EXTRACTED      PIC X(256).
               10  T-ERROR          PIC X(256).
