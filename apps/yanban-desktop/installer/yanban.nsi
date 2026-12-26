; 研伴图形安装向导（NSIS）
; 选型：NSIS 为当前最流行 Windows 安装器（WinGet 目录统计 25.3% 第一，
; electron-builder/Tauri/cc-haha 均用 NSIS 多用户选择页）。
; 向导只负责界面，安装逻辑复用已验收的 Go 安装核心（覆盖升级判定、
; 陌生目录拦截、卸载保数据、受限更新服务），不重复实现。
; 构建：makensis /DVERSION=1.3.18 /DPAYLOAD=<主程序exe> /DCORE=<Go安装核心exe>
;       /DICON=<研伴ico> /DWELCOME_BITMAP=<欢迎页品牌图bmp> yanban.nsi
;
; 退出码语义（1.3.18 写清，源于 1.3.16 真机「代码 -1」无日志可查）：
;   核心正常退出只返回 0 成功 / 1 其他失败 / 2 陌生目录 / 3 需管理员 /
;   4 研伴运行中关不掉。核心从不返回 -1。
;   ExecWait 启动失败（核心文件被杀软隔离/临时目录不可写）：错误标志置位、
;   退出码变量为空——与 -1 不是一回事，向导用 IfErrors 单独处理。
;   显示 -1 等其他代码：核心进程被外部终止（如杀软拦截未签名程序）。
;   核心全程写 %TEMP%\yanban-install.log，失败摘要写同目录
;   yanban-install-error.txt，向导弹窗明示原因与日志路径，并可重试。

Unicode True
!ifndef VERSION
  !define VERSION "1.3.21"
!endif
!ifndef PAYLOAD
  !define PAYLOAD "yanban-desktop.exe"
!endif
!ifndef CORE
  !define CORE "yanban-installer.exe"
!endif
!ifndef ICON
  !define ICON "yanban.ico"
!endif
!ifndef WELCOME_BITMAP
  !define WELCOME_BITMAP "yanban-welcome.bmp"
!endif
!ifndef OUTFILE
  !define OUTFILE "yanban-${VERSION}-setup.exe"
!endif

Name "研伴 ${VERSION}"
OutFile "${OUTFILE}"
BrandingText "研伴"
; 文件版本信息/发布者（安全中心/SmartScreen 减少匿名程序嫌疑）
VIProductVersion "${VERSION}.0"
VIAddVersionKey "CompanyName" "研伴 Yanban"
VIAddVersionKey "FileDescription" "研伴 Yanban 安装程序"
VIAddVersionKey "FileVersion" "${VERSION}"
VIAddVersionKey "InternalName" "yanban-setup"
VIAddVersionKey "LegalCopyright" "Copyright 2026 Chen Yang"
VIAddVersionKey "OriginalFilename" "yanban-${VERSION}-setup.exe"
VIAddVersionKey "ProductName" "研伴 Yanban"
VIAddVersionKey "ProductVersion" "${VERSION}"
; 非 solid LZMA：solid 在构建机 makensis 崩溃（Bus error），非 solid 体积接近
SetCompressor lzma
SetCompressorDictSize 16

; 多用户：所有用户默认在上（cc-haha 同款选择页），仅为我不弹管理员确认
!define MULTIUSER_EXECUTIONLEVEL Highest
!define MULTIUSER_MUI
!define MULTIUSER_INSTALLMODE_COMMANDLINE
!define MULTIUSER_INSTALLMODE_INSTDIR "Yanban"
!include "MultiUser.nsh"
!include "MUI2.nsh"
!include "LogicLib.nsh"
!include "FileFunc.nsh"

; 取消确认弹窗
!define MUI_ABORTWARNING
!define MUI_ABORTWARNING_TEXT "确定要取消安装研伴吗？"
; 研伴品牌图标（原版 512 高清图生成多尺寸 ICO：16/24/32/48/64/128/256）：
; setup 文件图标、向导窗口/标题栏/任务栏、内页右上角、卸载图标统一用它，
; 不再是 NSIS 默认图标。
!define MUI_ICON "${ICON}"
!define MUI_UNICON "${ICON}"
!define MUI_WELCOMEFINISHPAGE_BITMAP "${WELCOME_BITMAP}"

Var ScopeArg
Var ExitCode
Var Reason
Var LogPath
Var SilentUpdate
Var SilentTarget
Var SilentScope
Var SilentRestart
Var SilentResult

!insertmacro MUI_PAGE_WELCOME
!insertmacro MULTIUSER_PAGE_INSTALLMODE
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!define MUI_FINISHPAGE_RUN "$INSTDIR\yanban-desktop.exe"
!define MUI_FINISHPAGE_RUN_TEXT "立即运行研伴"
!insertmacro MUI_PAGE_FINISH

!insertmacro MUI_LANGUAGE "SimpChinese"

Function .onInit
  StrCpy $LogPath "$TEMP\yanban-install.log"
  ; 在线升级静默模式：应用下载校验后以 --silent-update 启动本 setup，
  ; 不出向导、无黑框，转发安装核心覆盖原目录并自动重启。
  ${GetParameters} $0
  ${GetOptions} $0 "--silent-update" $1
  IfErrors gui_init
  StrCpy $SilentUpdate "1"
  ${GetOptions} $0 "--target" $SilentTarget
  ${GetOptions} $0 "--scope" $SilentScope
  ${GetOptions} $0 "--result-file" $SilentResult
  ${GetOptions} $0 "--restart" $1
  IfErrors +2
  StrCpy $SilentRestart "1"
  SetSilent silent
  Return
  gui_init:
  !insertmacro MULTIUSER_INIT
FunctionEnd

; 静默更新结果文件（与应用 update-result.json 同构）
Function WriteSilentResult
  ${If} $SilentResult == ""
    Return
  ${EndIf}
  FileOpen $0 $SilentResult w
  ${If} $ExitCode == 0
    FileWrite $0 '{"status":"ok","version":"${VERSION}","reason":"已更新到 ${VERSION}，项目和设置已保留"}'
  ${Else}
    Call ReadReason
    FileWrite $0 '{"status":"failed","version":"${VERSION}","reason":"更新没装上，旧版本已保留"}'
  ${EndIf}
  FileClose $0
FunctionEnd

; 读取核心写的人话失败摘要（若有）到 $Reason
Function ReadReason
  StrCpy $Reason ""
  IfFileExists "$TEMP\yanban-install-error.txt" 0 done
    ClearErrors
    FileOpen $0 "$TEMP\yanban-install-error.txt" r
    IfErrors done
    FileRead $0 $Reason
    FileClose $0
  done:
FunctionEnd

Section "研伴" SecMain
  ; 主程序+核心只释放一次，静默/GUI 共用（同源重复 File 会让 makensis 崩）
  SetOutPath "$PLUGINSDIR"
  ClearErrors
  File /oname=yanban-desktop.exe "${PAYLOAD}"
  File /oname=yanban-installer.exe "${CORE}"
  ${If} $SilentUpdate == "1"
    Delete "$TEMP\yanban-install-error.txt"
    SetDetailsPrint none
    ${If} $SilentScope == "all-users"
      ExecWait '"$PLUGINSDIR\yanban-installer.exe" install --payload "$PLUGINSDIR\yanban-desktop.exe" --version ${VERSION} --scope $SilentScope --target "$SilentTarget" --register-update-task --log-file "$LogPath"' $ExitCode
    ${Else}
      ExecWait '"$PLUGINSDIR\yanban-installer.exe" install --payload "$PLUGINSDIR\yanban-desktop.exe" --version ${VERSION} --scope current-user --target "$SilentTarget" --log-file "$LogPath"' $ExitCode
    ${EndIf}
    IfErrors 0 +2
    StrCpy $ExitCode 1
    Call WriteSilentResult
    ${If} $SilentRestart == "1"
      Exec '"$SilentTarget\yanban-desktop.exe"'
    ${EndIf}
    SetErrorLevel $ExitCode
    Return
  ${EndIf}
  ${If} $MultiUser.InstallMode == "AllUsers"
    StrCpy $ScopeArg "all-users"
  ${Else}
    StrCpy $ScopeArg "current-user"
  ${EndIf}

  DetailPrint "正在安装研伴 ${VERSION} 到 $INSTDIR ..."
  DetailPrint "已有研伴目录将自动覆盖升级，项目和设置保留。"
  DetailPrint "若研伴正在运行，安装会自动先关闭它（项目和设置保留）。"
  DetailPrint "安装日志：$LogPath"

  DoInstall:
  IfErrors extract_failed
  IfFileExists "$PLUGINSDIR\yanban-installer.exe" core_ready
  Goto extract_failed
  core_ready:

  Delete "$TEMP\yanban-install-error.txt"
  ClearErrors
  ; 不把临时目录里的核心命令行打到详情区（用户看不懂、像报错）
  SetDetailsPrint none
  ; Go 核心：覆盖升级判定/陌生目录拦截(2)/需管理员(3)/运行中自动关闭(4)/
  ; 快捷方式/注册表/更新任务/全程日志
  ${If} $ScopeArg == "all-users"
    ExecWait '"$PLUGINSDIR\yanban-installer.exe" install --payload "$PLUGINSDIR\yanban-desktop.exe" --version ${VERSION} --scope $ScopeArg --target "$INSTDIR" --register-update-task --log-file "$LogPath"' $ExitCode
  ${Else}
    ExecWait '"$PLUGINSDIR\yanban-installer.exe" install --payload "$PLUGINSDIR\yanban-desktop.exe" --version ${VERSION} --scope $ScopeArg --target "$INSTDIR" --log-file "$LogPath"' $ExitCode
  ${EndIf}
  SetDetailsPrint both
  ; ExecWait 启动失败：错误标志置位、$ExitCode 为空（不是 -1）
  IfErrors launch_failed

  ${If} $ExitCode == 0
    DetailPrint "安装完成。"
    Goto done
  ${ElseIf} $ExitCode == 2
    MessageBox MB_ICONSTOP|MB_OK "目标目录不是研伴的安装目录，里面有其他文件。为避免误删，安装已取消，什么都没有写入。$\n$\n请选择空目录，或已有研伴的目录（将覆盖升级）。"
    Abort
  ${ElseIf} $ExitCode == 3
    Call ReadReason
    MessageBox MB_ICONEXCLAMATION|MB_OK "为所有用户安装需要管理员确认。旧版本已原样保留。$\n$\n$Reason$\n$\n请以管理员身份重新运行，或返回选择「仅为我安装」。$\n日志：$LogPath"
    Abort
  ${ElseIf} $ExitCode == 4
    Call ReadReason
    MessageBox MB_ICONEXCLAMATION|MB_RETRYCANCEL "研伴正在运行，未能自动关闭，旧版本已保留。$\n$\n$Reason$\n$\n请完全退出研伴（包括托盘图标）后点「重试」。$\n日志：$LogPath" IDRETRY DoInstall
    Abort
  ${ElseIf} $ExitCode == 1
    Call ReadReason
    MessageBox MB_ICONSTOP|MB_RETRYCANCEL "安装未完成，旧版本已保留。$\n$\n原因：$Reason$\n$\n可以点「重试」再试一次；若反复失败，请把日志文件发给我们排查：$\n$LogPath" IDRETRY DoInstall
    Abort
  ${Else}
    ; 核心从不返回此代码：进程被外部终止（常见为杀软拦截未签名程序）
    Call ReadReason
    MessageBox MB_ICONSTOP|MB_RETRYCANCEL "安装被中断（代码 $ExitCode），旧版本已保留。$\n$\n安装程序可能被杀毒软件拦截了。请暂时允许研伴安装程序运行，或把安装包加入杀毒软件信任名单后点「重试」。$\n$\n$Reason$\n日志：$LogPath" IDRETRY DoInstall
    Abort
  ${EndIf}

  extract_failed:
    MessageBox MB_ICONSTOP|MB_RETRYCANCEL "安装文件释放失败，旧版本已保留。$\n$\n可能是杀毒软件拦截，或临时目录不可写/空间不足。请允许研伴安装程序运行后点「重试」。$\n日志：$LogPath" IDRETRY DoInstall
    Abort

  launch_failed:
    MessageBox MB_ICONSTOP|MB_RETRYCANCEL "安装核心未能启动，旧版本已保留。$\n$\n可能是杀毒软件拦截了未签名的安装程序。请把安装包加入杀毒软件信任名单，或暂时关闭实时防护后点「重试」。$\n日志：$LogPath" IDRETRY DoInstall
    Abort

  done:
SectionEnd
